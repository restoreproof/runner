package report

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestFinalizeStatus(t *testing.T) {
	ok := Check{Status: Passed}
	bad := Check{Status: Failed}
	tests := []struct {
		name string
		r    Report
		want string
	}{
		{"passed", Report{Checks: []Check{ok}}, Passed},
		{"failed", Report{Checks: []Check{ok, bad}}, Failed},
		{"error", Report{Checks: []Check{ok}, Error: "boom"}, Error},
		{"no checks", Report{}, Passed},
	}
	for _, tc := range tests {
		tc.r.Finalize()
		if tc.r.Status != tc.want {
			t.Errorf("%s: got %s want %s", tc.name, tc.r.Status, tc.want)
		}
	}
}

func TestJSONShape(t *testing.T) {
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	r := Report{
		Schema: SchemaVersion, Drill: "d", Engine: "postgres", EngineVersion: "16",
		StartedAt: Time(now), FinishedAt: Time(now), RestoreSeconds: 1.5,
		Backup: NewBackup("s3://b/k", 10, "abc", now.Add(-8*time.Hour), now),
	}
	r.Finalize()
	data, _ := json.Marshal(r)
	var m map[string]any
	json.Unmarshal(data, &m)
	for _, k := range []string{"schema", "drill", "engine", "engine_version", "status", "started_at", "finished_at", "restore_seconds", "backup", "checks", "tables", "environment", "error"} {
		if _, ok := m[k]; !ok {
			t.Errorf("missing key %s in %s", k, data)
		}
	}
	b := m["backup"].(map[string]any)
	if b["age_hours"].(float64) != 8.0 || b["created_at"] != "2026-12-05T02:00:00Z" {
		t.Errorf("backup: %v", b)
	}
	if m["tables"] == nil || m["checks"] == nil {
		t.Error("tables/checks must be arrays, not null")
	}
}

func TestTopTablesTruncates(t *testing.T) {
	ts := make([]Table, 600)
	if got := len(TopTables(ts)); got != MaxTables {
		t.Errorf("got %d", got)
	}
}

func TestDetectEnvironment(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	e := DetectEnvironment(env(map[string]string{
		"GITHUB_ACTIONS": "true", "GITHUB_REPOSITORY": "acme/infra",
		"GITHUB_SERVER_URL": "https://github.com", "GITHUB_RUN_ID": "123",
	}), "0.1.0")
	if e.Runner != "github-actions" || e.RunURL != "https://github.com/acme/infra/actions/runs/123" || e.Repository != "acme/infra" {
		t.Errorf("%+v", e)
	}
	e = DetectEnvironment(env(map[string]string{"GITLAB_CI": "true", "CI_JOB_URL": "https://gl/j/1"}), "v")
	if e.Runner != "gitlab-ci" || e.RunURL != "https://gl/j/1" {
		t.Errorf("%+v", e)
	}
	if e = DetectEnvironment(env(map[string]string{"KUBERNETES_SERVICE_HOST": "10.0.0.1"}), "v"); e.Runner != "kubernetes" {
		t.Errorf("%+v", e)
	}
	if e = DetectEnvironment(env(nil), "v"); e.Runner != "local" {
		t.Errorf("%+v", e)
	}
}

func TestRenderers(t *testing.T) {
	r := &Report{Drill: "d", Engine: "postgres", EngineVersion: "16", Status: Failed,
		Checks: []Check{{Name: "a|b", Kind: "query", Status: Failed, Observed: "false", Expected: "true"}}}
	var buf bytes.Buffer
	WriteText(&buf, r)
	if !strings.Contains(buf.String(), "FAILED") || !strings.Contains(buf.String(), "a|b") {
		t.Errorf("text: %s", buf.String())
	}
	buf.Reset()
	WriteMarkdown(&buf, r)
	if !strings.Contains(buf.String(), `a\|b`) {
		t.Errorf("markdown not escaped: %s", buf.String())
	}
}

func client(srv *httptest.Server) *Client {
	return &Client{BaseURL: srv.URL, APIKey: "rp_live_secret", Sleep: func(time.Duration) {}}
}

func TestSendSuccessAndAuthHeader(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer rp_live_secret" || r.URL.Path != "/v1/runs" {
			t.Errorf("bad request %s %v", r.URL.Path, r.Header)
		}
		w.WriteHeader(201)
		w.Write([]byte(`{"id":"run_1","url":"https://x/runs/run_1"}`))
	}))
	defer srv.Close()
	res, err := client(srv).Send(context.Background(), &Report{})
	if err != nil || res.ID != "run_1" {
		t.Fatalf("%v %v", res, err)
	}
}

func TestSendRetries5xx(t *testing.T) {
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&n, 1) < 3 {
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(201)
		w.Write([]byte(`{"id":"run_2"}`))
	}))
	defer srv.Close()
	if res, err := client(srv).Send(context.Background(), &Report{}); err != nil || res.ID != "run_2" || n != 3 {
		t.Fatalf("res=%v err=%v attempts=%d", res, err, n)
	}
}

func TestSendGivesUpAfter3(t *testing.T) {
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&n, 1)
		w.WriteHeader(500)
	}))
	defer srv.Close()
	if _, err := client(srv).Send(context.Background(), &Report{}); err == nil || n != 3 {
		t.Fatalf("err=%v attempts=%d", err, n)
	}
}

func TestSendClientErrors(t *testing.T) {
	tests := []struct {
		code int
		body string
		want string
	}{
		{401, `{}`, "401"},
		{402, `{"error":"drill limit of 1 reached"}`, "drill limit of 1 reached"},
		{422, `{"message":"bad status"}`, "bad status"},
	}
	for _, tc := range tests {
		var n int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(&n, 1)
			w.WriteHeader(tc.code)
			w.Write([]byte(tc.body))
		}))
		_, err := client(srv).Send(context.Background(), &Report{})
		srv.Close()
		if err == nil || !strings.Contains(err.Error(), tc.want) || n != 1 {
			t.Errorf("%d: err=%v attempts=%d", tc.code, err, n)
		}
		if tc.code == 401 && err != ErrUnauthorized {
			t.Errorf("401 should be ErrUnauthorized, got %v", err)
		}
		if err != nil && strings.Contains(err.Error(), "rp_live_secret") {
			t.Error("api key leaked in error")
		}
	}
}
