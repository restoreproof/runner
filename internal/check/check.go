// Package check evaluates drill assertions against a restored database.
package check

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/restoreproof/runner/internal/config"
	"github.com/restoreproof/runner/internal/report"
)

// Kinds of checks.
const (
	KindRestore   = "restore"
	KindMinTables = "min_tables"
	KindTableRows = "table_rows"
	KindQuery     = "query"
	KindRTO       = "rto"
	KindRPO       = "rpo"
)

// Inspector reads facts from the restored database.
type Inspector interface {
	// Tables lists user tables with estimated row counts, largest first.
	Tables(ctx context.Context) ([]report.Table, error)
	// Count returns the exact row count of a table (schema-qualified or not).
	Count(ctx context.Context, table string) (int64, error)
	// Scalar runs SQL expected to return exactly one row and column.
	Scalar(ctx context.Context, sql string) (string, error)
}

// Input is everything check evaluation needs.
type Input struct {
	RestoreOK      bool
	RestoreDetail  string
	RestoreSeconds float64
	// BackupAgeHours is negative when unknown.
	BackupAgeHours float64
	DB             Inspector
	QueryTimeout   time.Duration
}

const notRun = "not evaluated: restore failed"

// Run evaluates every configured check. It returns the check results and the
// table list for the report (estimates, overridden by exact counts for
// asserted tables).
func Run(ctx context.Context, cfg config.Checks, in Input) ([]report.Check, []report.Table) {
	if in.QueryTimeout == 0 {
		in.QueryTimeout = 5 * time.Minute
	}
	checks := []report.Check{Restore(in.RestoreOK, in.RestoreDetail)}
	var tables []report.Table

	if in.RestoreOK && in.DB != nil {
		var err error
		if tables, err = in.DB.Tables(ctx); err != nil {
			checks = append(checks, report.Check{Name: "table inventory", Kind: KindTableRows, Status: report.Failed, Detail: err.Error()})
		}
	}

	if cfg.MinTables != nil {
		checks = append(checks, MinTables(len(tables), *cfg.MinTables, in.RestoreOK))
	}
	for _, t := range cfg.Tables {
		c, rows := tableRows(ctx, in, t)
		checks = append(checks, c)
		if rows >= 0 {
			tables = setRows(tables, t.Name, rows)
		}
	}
	for _, q := range cfg.Queries {
		checks = append(checks, query(ctx, in, q))
	}
	if cfg.MaxRestoreSeconds != nil {
		checks = append(checks, RTO(in.RestoreSeconds, *cfg.MaxRestoreSeconds))
	}
	if cfg.MaxBackupAgeHours != nil && in.BackupAgeHours >= 0 {
		checks = append(checks, RPO(in.BackupAgeHours, *cfg.MaxBackupAgeHours))
	}
	return checks, tables
}

// Restore builds the "restore completed" check.
func Restore(ok bool, detail string) report.Check {
	return report.Check{Name: "restore completed", Kind: KindRestore, Status: status(ok), Detail: detail}
}

// MinTables checks the number of restored tables.
func MinTables(observed, min int, restoreOK bool) report.Check {
	c := report.Check{Name: "min_tables", Kind: KindMinTables, Observed: strconv.Itoa(observed), Expected: fmt.Sprintf(">= %d", min)}
	if !restoreOK {
		c.Status, c.Detail = report.Failed, notRun
		return c
	}
	c.Status = status(observed >= min)
	return c
}

// TableRows builds a table_rows check from an observed exact count.
func TableRows(name string, observed, min int64) report.Check {
	return report.Check{
		Name: name + " rows", Kind: KindTableRows, Status: status(observed >= min),
		Observed: strconv.FormatInt(observed, 10), Expected: fmt.Sprintf(">= %d", min),
	}
}

// RTO checks restore duration against the target.
func RTO(seconds, max float64) report.Check {
	return report.Check{
		Name: "RTO", Kind: KindRTO, Status: status(seconds <= max),
		Observed: fmt.Sprintf("%.0fs", seconds), Expected: fmt.Sprintf("<= %gs", max),
	}
}

// RPO checks backup age against the target.
func RPO(ageHours, max float64) report.Check {
	return report.Check{
		Name: "RPO", Kind: KindRPO, Status: status(ageHours <= max),
		Observed: fmt.Sprintf("%.1fh", ageHours), Expected: fmt.Sprintf("<= %gh", max),
	}
}

// Truthy interprets a SQL scalar as a boolean: true/t/1 or any non-zero number.
func Truthy(s string) bool {
	switch v := strings.ToLower(strings.TrimSpace(s)); v {
	case "true", "t":
		return true
	case "", "false", "f":
		return false
	default:
		n, err := strconv.ParseFloat(v, 64)
		return err == nil && n != 0
	}
}

func tableRows(ctx context.Context, in Input, t config.TableCheck) (report.Check, int64) {
	c := report.Check{Name: t.Name + " rows", Kind: KindTableRows, Expected: fmt.Sprintf(">= %d", t.MinRows)}
	if !in.RestoreOK || in.DB == nil {
		c.Status, c.Detail = report.Failed, notRun
		return c, -1
	}
	cctx, cancel := context.WithTimeout(ctx, in.QueryTimeout)
	defer cancel()
	n, err := in.DB.Count(cctx, t.Name)
	if err != nil {
		c.Status, c.Detail = report.Failed, err.Error()
		return c, -1
	}
	return TableRows(t.Name, n, t.MinRows), n
}

func query(ctx context.Context, in Input, q config.QueryCheck) report.Check {
	c := report.Check{Name: q.Name, Kind: KindQuery, Expected: "true"}
	if !in.RestoreOK || in.DB == nil {
		c.Status, c.Detail = report.Failed, notRun
		return c
	}
	cctx, cancel := context.WithTimeout(ctx, in.QueryTimeout)
	defer cancel()
	v, err := in.DB.Scalar(cctx, q.SQL)
	if err != nil {
		c.Status, c.Detail = report.Failed, err.Error()
		return c
	}
	c.Observed = v
	c.Status = status(Truthy(v))
	return c
}

// setRows replaces or inserts an exact count, keeping the list largest-first.
func setRows(tables []report.Table, name string, rows int64) []report.Table {
	found := false
	for i := range tables {
		if tables[i].Name == name || strings.HasSuffix(tables[i].Name, "."+name) && !strings.Contains(name, ".") {
			tables[i].Rows, found = rows, true
		}
	}
	if !found {
		tables = append(tables, report.Table{Name: name, Rows: rows})
	}
	// insertion sort: lists are mostly sorted already
	for i := 1; i < len(tables); i++ {
		for j := i; j > 0 && tables[j].Rows > tables[j-1].Rows; j-- {
			tables[j], tables[j-1] = tables[j-1], tables[j]
		}
	}
	return tables
}

func status(ok bool) string {
	if ok {
		return report.Passed
	}
	return report.Failed
}
