// Package report builds the drill report (the CLI -> API JSON contract) and
// renders it for humans.
package report

import (
	"math"
	"os"
	"time"
)

// SchemaVersion is the report schema number.
const SchemaVersion = 1

// Status values for reports and checks.
const (
	Passed = "passed"
	Failed = "failed"
	Error  = "error"
)

// Report is the JSON document POSTed to /v1/runs.
type Report struct {
	Schema         int         `json:"schema"`
	Drill          string      `json:"drill"`
	Engine         string      `json:"engine"`
	EngineVersion  string      `json:"engine_version"`
	Status         string      `json:"status"`
	StartedAt      string      `json:"started_at"`
	FinishedAt     string      `json:"finished_at"`
	RestoreSeconds float64     `json:"restore_seconds"`
	Backup         *Backup     `json:"backup,omitempty"`
	Checks         []Check     `json:"checks"`
	Tables         []Table     `json:"tables"`
	Environment    Environment `json:"environment"`
	Error          string      `json:"error"`
}

// Backup describes the restored backup.
type Backup struct {
	URI       string  `json:"uri"`
	SizeBytes int64   `json:"size_bytes"`
	SHA256    string  `json:"sha256"`
	CreatedAt string  `json:"created_at"`
	AgeHours  float64 `json:"age_hours"`
}

// Check is the result of one assertion.
type Check struct {
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Status   string `json:"status"`
	Detail   string `json:"detail,omitempty"`
	Observed string `json:"observed"`
	Expected string `json:"expected"`
}

// Table is a table with its row count.
type Table struct {
	Name string `json:"name"`
	Rows int64  `json:"rows"`
}

// Environment describes where the drill ran.
type Environment struct {
	Runner     string `json:"runner"`
	Repository string `json:"repository,omitempty"`
	RunURL     string `json:"run_url,omitempty"`
	CLIVersion string `json:"cli_version"`
	Hostname   string `json:"hostname"`
}

// MaxTables is the maximum number of tables included in a report.
const MaxTables = 500

// Time formats t as RFC 3339 in UTC with second precision.
func Time(t time.Time) string { return t.UTC().Truncate(time.Second).Format(time.RFC3339) }

// Round1 rounds to one decimal place.
func Round1(f float64) float64 { return math.Round(f*10) / 10 }

// NewBackup converts fetched backup metadata into the report form.
func NewBackup(uri string, size int64, sha string, created, now time.Time) *Backup {
	age := now.Sub(created).Hours()
	if age < 0 {
		age = 0
	}
	return &Backup{URI: uri, SizeBytes: size, SHA256: sha, CreatedAt: Time(created), AgeHours: Round1(age)}
}

// TopTables sorts nothing; it truncates an already largest-first list to MaxTables.
func TopTables(tables []Table) []Table {
	if tables == nil {
		return []Table{}
	}
	if len(tables) > MaxTables {
		return tables[:MaxTables]
	}
	return tables
}

// Finalize derives Status from the checks unless an error is already recorded.
func (r *Report) Finalize() {
	if r.Checks == nil {
		r.Checks = []Check{}
	}
	r.Tables = TopTables(r.Tables)
	switch {
	case r.Error != "":
		r.Status = Error
	case AnyFailed(r.Checks):
		r.Status = Failed
	default:
		r.Status = Passed
	}
}

// AnyFailed reports whether any check failed.
func AnyFailed(cs []Check) bool {
	for _, c := range cs {
		if c.Status != Passed {
			return true
		}
	}
	return false
}

// DetectEnvironment inspects CI environment variables.
func DetectEnvironment(getenv func(string) string, version string) Environment {
	host, _ := os.Hostname()
	e := Environment{Runner: "local", CLIVersion: version, Hostname: host}
	switch {
	case getenv("GITHUB_ACTIONS") != "":
		e.Runner = "github-actions"
		e.Repository = getenv("GITHUB_REPOSITORY")
		if srv, id := getenv("GITHUB_SERVER_URL"), getenv("GITHUB_RUN_ID"); e.Repository != "" && id != "" {
			if srv == "" {
				srv = "https://github.com"
			}
			e.RunURL = srv + "/" + e.Repository + "/actions/runs/" + id
		}
	case getenv("GITLAB_CI") != "":
		e.Runner = "gitlab-ci"
		e.Repository = getenv("CI_PROJECT_PATH")
		e.RunURL = getenv("CI_JOB_URL")
	case getenv("KUBERNETES_SERVICE_HOST") != "":
		e.Runner = "kubernetes"
	}
	return e
}
