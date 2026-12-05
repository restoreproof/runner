package config

import (
	"strings"
	"testing"
)

const valid = `
version: 1
drills:
  - name: prod-postgres
    engine: postgres
    engine_version: 16
    source:
      s3:
        bucket: my-backups
        prefix: pg/prod/
    checks:
      min_tables: 10
      tables:
        - {name: public.users, min_rows: 1000}
      queries:
        - {name: q, sql: "select true"}
      max_restore_seconds: 900
      max_backup_age_hours: 26
`

func TestParseValidAppliesDefaults(t *testing.T) {
	cfg, err := Parse([]byte(valid))
	if err != nil {
		t.Fatal(err)
	}
	d := cfg.Drills[0]
	if d.EngineVersion != "16" || d.Format != "custom" {
		t.Errorf("defaults: version=%q format=%q", d.EngineVersion, d.Format)
	}
	if *d.Checks.MinTables != 10 || d.Checks.Tables[0].MinRows != 1000 {
		t.Errorf("checks not parsed: %+v", d.Checks)
	}
}

func TestMySQLDefaults(t *testing.T) {
	cfg, err := Parse([]byte("version: 1\ndrills:\n- {name: m, engine: mysql, source: {file: x.sql}}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if d := cfg.Drills[0]; d.EngineVersion != "8" || d.Format != "plain" {
		t.Errorf("got %+v", d)
	}
}

func TestParseErrors(t *testing.T) {
	tests := []struct{ name, doc, want string }{
		{"empty", "", "config is empty"},
		{"bad version", "version: 2\ndrills: []\n", "version: must be 1"},
		{"bad name", "version: 1\ndrills:\n- {name: Prod_DB, engine: postgres, source: {file: a}}\n", "name \"Prod_DB\" is invalid"},
		{"bad engine", "version: 1\ndrills:\n- {name: a, engine: oracle, source: {file: a}}\n", "engine \"oracle\" is invalid"},
		{"no source", "version: 1\ndrills:\n- {name: a, engine: postgres}\n", "exactly one of s3, file or command"},
		{"two sources", "version: 1\ndrills:\n- {name: a, engine: postgres, source: {file: a, command: b}}\n", "found 2"},
		{"mysql custom", "version: 1\ndrills:\n- {name: a, engine: mysql, format: custom, source: {file: a}}\n", "invalid for mysql"},
		{"s3 no bucket", "version: 1\ndrills:\n- {name: a, engine: postgres, source: {s3: {prefix: x}}}\n", "s3.bucket is required"},
		{"duplicate", "version: 1\ndrills:\n- {name: a, engine: postgres, source: {file: a}}\n- {name: a, engine: postgres, source: {file: a}}\n", "duplicate drill name"},
		{"unknown field", "version: 1\ndrills:\n- {name: a, engine: postgres, sourse: {file: a}}\n", "field sourse not found"},
		{"empty query", "version: 1\ndrills:\n- {name: a, engine: postgres, source: {file: a}, checks: {queries: [{name: q}]}}\n", "sql is required"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.doc))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestSelect(t *testing.T) {
	cfg, _ := Parse([]byte(valid))
	if ds, err := cfg.Select(""); err != nil || len(ds) != 1 {
		t.Fatalf("all: %v %v", ds, err)
	}
	if _, err := cfg.Select("nope"); err == nil {
		t.Fatal("expected error for unknown drill")
	}
}
