package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func exec(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := run(context.Background(), args, &out, &errb)
	return code, out.String(), errb.String()
}

func TestExitCodes(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.yml")
	bad := filepath.Join(dir, "bad.yml")
	os.WriteFile(good, []byte("version: 1\ndrills:\n- {name: a, engine: postgres, source: {file: x}}\n"), 0o600)
	os.WriteFile(bad, []byte("version: 1\ndrills:\n- {name: A, engine: postgres}\n"), 0o600)

	tests := []struct {
		name string
		args []string
		code int
		out  string
	}{
		{"no args", nil, 2, ""},
		{"unknown", []string{"nope"}, 2, ""},
		{"version", []string{"version"}, 0, "restoreproof dev"},
		{"validate ok", []string{"validate", "--config", good}, 0, "1 drill"},
		{"validate bad", []string{"validate", "--config", bad}, 2, ""},
		{"validate missing", []string{"validate", "--config", dir + "/none.yml"}, 2, ""},
		{"drill bad flag", []string{"drill", "--bogus"}, 2, ""},
		{"drill unknown name", []string{"drill", "--config", good, "--drill", "zzz"}, 2, ""},
	}
	for _, tc := range tests {
		code, out, _ := exec(t, tc.args...)
		if code != tc.code || !strings.Contains(out, tc.out) {
			t.Errorf("%s: code=%d out=%q", tc.name, code, out)
		}
	}
}

func TestDrillErrorExitsOneAndWritesOutput(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "c.yml")
	os.WriteFile(cfg, []byte("version: 1\ndrills:\n- {name: a, engine: postgres, source: {file: "+dir+"/missing.dump}}\n"), 0o600)
	t.Setenv("RESTOREPROOF_API_KEY", "")
	t.Setenv("GITHUB_STEP_SUMMARY", filepath.Join(dir, "summary.md"))
	outFile := filepath.Join(dir, "r.json")
	code, stdout, _ := exec(t, "drill", "--config", cfg, "--output", outFile)
	if code != 1 || !strings.Contains(stdout, "ERROR") {
		t.Fatalf("code=%d out=%s", code, stdout)
	}
	data, err := os.ReadFile(outFile)
	if err != nil || !strings.Contains(string(data), `"status": "error"`) {
		t.Errorf("%v %s", err, data)
	}
	if s, _ := os.ReadFile(filepath.Join(dir, "summary.md")); !strings.Contains(string(s), "RestoreProof drill") {
		t.Errorf("summary missing: %s", s)
	}
}

func TestDSNModeRejectsMultipleDrills(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "c.yml")
	os.WriteFile(cfg, []byte("version: 1\ndrills:\n- {name: a, engine: postgres, source: {file: x}}\n- {name: b, engine: postgres, source: {file: y}}\n"), 0o600)
	t.Setenv("RESTOREPROOF_TARGET_DSN", "postgres://u:p@localhost/db")
	t.Setenv("RESTOREPROOF_API_KEY", "")
	if code, _, errOut := exec(t, "drill", "--config", cfg, "--no-report"); code != 2 || !strings.Contains(errOut, "--drill") {
		t.Errorf("code=%d stderr=%s", code, errOut)
	}
}
