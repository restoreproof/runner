// Package drill orchestrates one restore drill end to end.
package drill

import (
	"context"
	"fmt"
	"time"

	"github.com/restoreproof/runner/internal/check"
	"github.com/restoreproof/runner/internal/config"
	"github.com/restoreproof/runner/internal/engine"
	"github.com/restoreproof/runner/internal/execx"
	"github.com/restoreproof/runner/internal/report"
	"github.com/restoreproof/runner/internal/source"
	"github.com/restoreproof/runner/internal/target"
)

// Runner executes drills. All fields are injectable for tests.
type Runner struct {
	Env         report.Environment
	Exec        execx.Runner
	Now         func() time.Time
	Engine      func(name string) (engine.Engine, error)
	OpenSource  func(context.Context, config.Source) (source.Source, error)
	StartTarget func(ctx context.Context, eng engine.Engine, d config.Drill) (*target.Target, error)
	// Logf receives progress lines (never secrets).
	Logf func(format string, a ...any)
}

// NewRunner returns a Runner wired to real docker, S3 and the system clock.
func NewRunner(env report.Environment, logf func(string, ...any)) *Runner {
	r := &Runner{Env: env, Exec: execx.OS{}, Now: time.Now, Engine: engine.For, OpenSource: source.New, Logf: logf}
	r.StartTarget = r.startTarget
	return r
}

func (r *Runner) startTarget(ctx context.Context, eng engine.Engine, d config.Drill) (*target.Target, error) {
	if t := target.FromEnv(); t != nil {
		return t, nil
	}
	pw, err := target.RandomPassword()
	if err != nil {
		return nil, err
	}
	t, err := target.StartDocker(ctx, r.Exec, eng.DockerSpec(d.EngineVersion, pw), pw)
	if err != nil {
		return nil, err
	}
	t.DSN = eng.DSN(t.Addr, pw)
	return t, nil
}

func (r *Runner) logf(format string, a ...any) {
	if r.Logf != nil {
		r.Logf(format, a...)
	}
}

// Run executes the drill and always returns a finalized report. Infrastructure
// failures (fetching, starting the database) yield status "error"; failed
// assertions yield "failed".
func (r *Runner) Run(ctx context.Context, d config.Drill) *report.Report {
	rep := &report.Report{
		Schema: report.SchemaVersion, Drill: d.Name, Engine: d.Engine, EngineVersion: d.EngineVersion,
		StartedAt: report.Time(r.Now()), Environment: r.Env,
	}
	if err := r.execute(ctx, d, rep); err != nil {
		rep.Error = err.Error()
	}
	// Errors and check details can echo tool/driver output (e.g. a source
	// command's stderr); never let embedded connection-string passwords reach
	// the report, the job summary or the API.
	rep.Error = execx.RedactCredentials(rep.Error)
	for i := range rep.Checks {
		rep.Checks[i].Detail = execx.RedactCredentials(rep.Checks[i].Detail)
	}
	rep.FinishedAt = report.Time(r.Now())
	rep.Finalize()
	return rep
}

func (r *Runner) execute(ctx context.Context, d config.Drill, rep *report.Report) error {
	eng, err := r.Engine(d.Engine)
	if err != nil {
		return err
	}
	src, err := r.OpenSource(ctx, d.Source)
	if err != nil {
		return fmt.Errorf("source: %w", err)
	}
	r.logf("[%s] fetching backup", d.Name)
	backup, err := src.Fetch(ctx)
	if err != nil {
		return fmt.Errorf("fetching backup: %w", err)
	}
	defer backup.Close()
	fetchedAt := r.Now()
	rep.Backup = report.NewBackup(backup.URI, backup.Size, backup.SHA256, backup.CreatedAt, fetchedAt)
	// RPO is judged on the exact age; the report value is rounded to 0.1h,
	// which would let a backup up to 3 minutes past the target pass.
	ageHours := max(fetchedAt.Sub(backup.CreatedAt).Hours(), 0)
	r.logf("[%s] backup %s (%d bytes, age %.1fh)", d.Name, backup.URI, backup.Size, rep.Backup.AgeHours)

	r.logf("[%s] starting throwaway %s %s", d.Name, d.Engine, d.EngineVersion)
	tgt, err := r.StartTarget(ctx, eng, d)
	if err != nil {
		return fmt.Errorf("starting target database: %w", err)
	}
	defer func() {
		if err := tgt.Close(); err != nil {
			r.logf("[%s] warning: cleaning up target database: %v", d.Name, err)
		}
	}()
	db, err := eng.Open(ctx, tgt.DSN)
	if err != nil {
		return fmt.Errorf("connecting to target database: %w", err)
	}
	defer db.Close()

	r.logf("[%s] restoring", d.Name)
	in, err := backup.Open()
	if err != nil {
		return fmt.Errorf("opening backup: %w", err)
	}
	t0 := r.Now()
	res, err := eng.Restore(ctx, r.Exec, tgt, in, d.Format)
	rep.RestoreSeconds = report.Round1(r.Now().Sub(t0).Seconds())
	in.Close()
	if err != nil {
		return fmt.Errorf("restore: %w", err)
	}

	r.logf("[%s] running checks", d.Name)
	rep.Checks, rep.Tables = check.Run(ctx, d.Checks, check.Input{
		RestoreOK:      res.OK,
		RestoreDetail:  res.Detail,
		RestoreSeconds: rep.RestoreSeconds,
		BackupAgeHours: ageHours,
		DB:             db,
	})
	return nil
}
