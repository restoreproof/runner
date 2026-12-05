package check

import (
	"context"
	"errors"
	"testing"

	"github.com/restoreproof/runner/internal/config"
	"github.com/restoreproof/runner/internal/report"
)

func TestTruthy(t *testing.T) {
	yes := []string{"true", "TRUE", "t", "T", "1", " 1 ", "42", "-1", "0.5"}
	no := []string{"", "false", "f", "0", "0.0", "NULL", "abc", "no"}
	for _, s := range yes {
		if !Truthy(s) {
			t.Errorf("Truthy(%q) = false", s)
		}
	}
	for _, s := range no {
		if Truthy(s) {
			t.Errorf("Truthy(%q) = true", s)
		}
	}
}

func TestThresholdChecks(t *testing.T) {
	if c := RTO(201.4, 900); c.Status != report.Passed || c.Observed != "201s" || c.Expected != "<= 900s" {
		t.Errorf("%+v", c)
	}
	if c := RTO(901, 900); c.Status != report.Failed {
		t.Errorf("%+v", c)
	}
	if c := RPO(8.0, 26); c.Status != report.Passed || c.Observed != "8.0h" || c.Expected != "<= 26h" {
		t.Errorf("%+v", c)
	}
	if c := RPO(30, 26); c.Status != report.Failed {
		t.Errorf("%+v", c)
	}
	if c := MinTables(42, 10, true); c.Status != report.Passed || c.Expected != ">= 10" {
		t.Errorf("%+v", c)
	}
	if c := MinTables(3, 10, true); c.Status != report.Failed {
		t.Errorf("%+v", c)
	}
	if c := TableRows("public.users", 10233, 1000); c.Name != "public.users rows" || c.Status != report.Passed {
		t.Errorf("%+v", c)
	}
}

type fakeDB struct {
	tables []report.Table
	counts map[string]int64
	scalar map[string]string
}

func (f fakeDB) Tables(context.Context) ([]report.Table, error) { return f.tables, nil }
func (f fakeDB) Count(_ context.Context, t string) (int64, error) {
	if n, ok := f.counts[t]; ok {
		return n, nil
	}
	return 0, errors.New("relation does not exist")
}
func (f fakeDB) Scalar(_ context.Context, q string) (string, error) {
	if v, ok := f.scalar[q]; ok {
		return v, nil
	}
	return "", errors.New("syntax error")
}

func ptr[T any](v T) *T { return &v }

func TestRunAllChecks(t *testing.T) {
	cfg := config.Checks{
		MinTables:         ptr(2),
		Tables:            []config.TableCheck{{Name: "public.users", MinRows: 1000}, {Name: "public.orders", MinRows: 1}, {Name: "public.ghost", MinRows: 1}},
		Queries:           []config.QueryCheck{{Name: "recent", SQL: "q1"}, {Name: "empty", SQL: "q2"}, {Name: "broken", SQL: "q3"}},
		MaxRestoreSeconds: ptr(900.0),
		MaxBackupAgeHours: ptr(26.0),
	}
	db := fakeDB{
		tables: []report.Table{{Name: "public.users", Rows: 5}, {Name: "public.orders", Rows: 1}},
		counts: map[string]int64{"public.users": 10233, "public.orders": 0},
		scalar: map[string]string{"q1": "true", "q2": "0"},
	}
	checks, tables := Run(context.Background(), cfg, Input{RestoreOK: true, RestoreSeconds: 201.4, BackupAgeHours: 8, DB: db})

	want := map[string]string{
		"restore completed":  report.Passed,
		"min_tables":         report.Passed,
		"public.users rows":  report.Passed,
		"public.orders rows": report.Failed,
		"public.ghost rows":  report.Failed,
		"recent":             report.Passed,
		"empty":              report.Failed,
		"broken":             report.Failed,
		"RTO":                report.Passed,
		"RPO":                report.Passed,
	}
	if len(checks) != len(want) {
		t.Fatalf("got %d checks: %+v", len(checks), checks)
	}
	for _, c := range checks {
		if want[c.Name] != c.Status {
			t.Errorf("%s: got %s want %s (%+v)", c.Name, c.Status, want[c.Name], c)
		}
	}
	if tables[0].Name != "public.users" || tables[0].Rows != 10233 {
		t.Errorf("exact counts should override estimates and sort largest first: %+v", tables)
	}
}

func TestRunRestoreFailedSkipsDBChecks(t *testing.T) {
	cfg := config.Checks{MinTables: ptr(1), Queries: []config.QueryCheck{{Name: "q", SQL: "x"}}, Tables: []config.TableCheck{{Name: "t"}}}
	checks, _ := Run(context.Background(), cfg, Input{RestoreOK: false, RestoreDetail: "pg_restore exit 1", BackupAgeHours: -1})
	if len(checks) != 4 {
		t.Fatalf("%+v", checks)
	}
	for _, c := range checks {
		if c.Status != report.Failed {
			t.Errorf("%s should fail: %+v", c.Name, c)
		}
	}
}

func TestRPOSkippedWhenAgeUnknown(t *testing.T) {
	checks, _ := Run(context.Background(), config.Checks{MaxBackupAgeHours: ptr(1.0)}, Input{RestoreOK: true, BackupAgeHours: -1})
	if len(checks) != 1 {
		t.Errorf("%+v", checks)
	}
}
