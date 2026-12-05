package drill

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/restoreproof/runner/internal/config"
	"github.com/restoreproof/runner/internal/engine"
	"github.com/restoreproof/runner/internal/execx"
	"github.com/restoreproof/runner/internal/report"
	"github.com/restoreproof/runner/internal/source"
	"github.com/restoreproof/runner/internal/target"
)

type fakeSource struct {
	path string
	err  error
}

func (f fakeSource) Fetch(context.Context) (*source.Backup, error) {
	if f.err != nil {
		return nil, f.err
	}
	b, err := source.File{Path: f.path}.Fetch(context.Background())
	return b, err
}

func newRunner(t *testing.T, src fakeSource, ex execx.Runner) *Runner {
	t.Helper()
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	return &Runner{
		Exec:   ex,
		Engine: engine.For,
		Now:    func() time.Time { return now },
		OpenSource: func(context.Context, config.Source) (source.Source, error) {
			return src, nil
		},
		StartTarget: func(context.Context, engine.Engine, config.Drill) (*target.Target, error) {
			return nil, errors.New("docker unavailable")
		},
	}
}

func TestRunSourceFailureIsError(t *testing.T) {
	r := newRunner(t, fakeSource{err: errors.New("no backup objects found")}, nil)
	rep := r.Run(context.Background(), config.Drill{Name: "d", Engine: "postgres", EngineVersion: "16", Format: "custom"})
	if rep.Status != report.Error || !strings.Contains(rep.Error, "no backup objects") || rep.Backup != nil {
		t.Errorf("%+v", rep)
	}
	if rep.Checks == nil || rep.Tables == nil {
		t.Error("checks/tables must be non-nil for JSON")
	}
}

func TestRunTargetFailureIsError(t *testing.T) {
	dump := t.TempDir() + "/b.dump"
	if err := writeFile(dump, "PGDMP"); err != nil {
		t.Fatal(err)
	}
	r := newRunner(t, fakeSource{path: dump}, nil)
	rep := r.Run(context.Background(), config.Drill{Name: "d", Engine: "postgres", EngineVersion: "16", Format: "custom"})
	if rep.Status != report.Error || !strings.Contains(rep.Error, "docker unavailable") {
		t.Errorf("%+v", rep)
	}
	if rep.Backup == nil || rep.Backup.SHA256 == "" {
		t.Error("backup metadata should be reported even when the target fails")
	}
}

func TestRunUnknownEngine(t *testing.T) {
	rep := newRunner(t, fakeSource{}, nil).Run(context.Background(), config.Drill{Name: "d", Engine: "oracle"})
	if rep.Status != report.Error {
		t.Errorf("%+v", rep)
	}
}

func writeFile(path, content string) error { return os.WriteFile(path, []byte(content), 0o600) }

type fakeEngine struct {
	restoreOK bool
	db        fakeDB
}

type fakeDB struct{}

func (fakeDB) Tables(context.Context) ([]report.Table, error) {
	return []report.Table{{Name: "public.users", Rows: 10}}, nil
}
func (fakeDB) Count(context.Context, string) (int64, error)   { return 2000, nil }
func (fakeDB) Scalar(context.Context, string) (string, error) { return "t", nil }
func (fakeDB) Close() error                                   { return nil }

func (fakeEngine) DockerSpec(string, string) target.Spec { return target.Spec{} }
func (fakeEngine) DSN(string, string) string             { return "dsn" }
func (e fakeEngine) Restore(_ context.Context, _ execx.Runner, _ *target.Target, in io.Reader, _ string) (engine.RestoreResult, error) {
	b, _ := io.ReadAll(in)
	if string(b) != "PGDMP" {
		return engine.RestoreResult{}, errors.New("backup contents not streamed")
	}
	return engine.RestoreResult{OK: e.restoreOK, Detail: "fake restore"}, nil
}
func (e fakeEngine) Open(context.Context, string) (engine.DB, error) { return e.db, nil }

func happyRunner(t *testing.T, restoreOK bool) *Runner {
	dump := t.TempDir() + "/b.dump"
	if err := writeFile(dump, "PGDMP"); err != nil {
		t.Fatal(err)
	}
	r := newRunner(t, fakeSource{path: dump}, nil)
	r.Engine = func(string) (engine.Engine, error) { return fakeEngine{restoreOK: restoreOK}, nil }
	r.StartTarget = func(context.Context, engine.Engine, config.Drill) (*target.Target, error) {
		return &target.Target{DSN: "dsn"}, nil
	}
	return r
}

func TestRunPassed(t *testing.T) {
	min := 1
	d := config.Drill{Name: "d", Engine: "postgres", EngineVersion: "16", Format: "custom",
		Checks: config.Checks{MinTables: &min, Tables: []config.TableCheck{{Name: "public.users", MinRows: 1000}}}}
	rep := happyRunner(t, true).Run(context.Background(), d)
	if rep.Status != report.Passed || len(rep.Checks) != 3 || rep.Tables[0].Rows != 2000 {
		t.Errorf("%+v", rep)
	}
	if rep.StartedAt != "2026-12-05T10:00:00Z" || rep.Backup == nil {
		t.Errorf("%+v", rep)
	}
}

func TestRunRestoreFailureIsFailed(t *testing.T) {
	min := 1
	d := config.Drill{Name: "d", Engine: "postgres", EngineVersion: "16", Format: "custom", Checks: config.Checks{MinTables: &min}}
	rep := happyRunner(t, false).Run(context.Background(), d)
	if rep.Status != report.Failed || rep.Error != "" {
		t.Errorf("%+v", rep)
	}
}

func TestRunRedactsCredentialsInError(t *testing.T) {
	r := newRunner(t, fakeSource{err: errors.New("source command failed: could not connect to postgres://app:hunter2@prod-db/app")}, nil)
	rep := r.Run(context.Background(), config.Drill{Name: "d", Engine: "postgres", EngineVersion: "16", Format: "custom"})
	if strings.Contains(rep.Error, "hunter2") || !strings.Contains(rep.Error, "app:***@prod-db") {
		t.Errorf("password leaked into report error: %q", rep.Error)
	}
}

func TestRunRPOUsesExactAge(t *testing.T) {
	dump := t.TempDir() + "/b.dump"
	if err := writeFile(dump, "PGDMP"); err != nil {
		t.Fatal(err)
	}
	r := happyRunner(t, true)
	r.OpenSource = func(context.Context, config.Source) (source.Source, error) { return fakeSource{path: dump}, nil }
	// 26h02m old: reported as 26.0h, but it is past a 26h RPO target.
	if err := os.Chtimes(dump, time.Time{}, r.Now().Add(-26*time.Hour-2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	maxAge := 26.0
	rep := r.Run(context.Background(), config.Drill{Name: "d", Engine: "postgres", EngineVersion: "16", Format: "custom",
		Checks: config.Checks{MaxBackupAgeHours: &maxAge}})
	if rep.Status != report.Failed {
		t.Errorf("RPO breach must fail the drill: %+v", rep.Checks)
	}
}
