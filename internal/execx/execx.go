// Package execx runs external commands with bounded output capture.
package execx

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// Command describes a process to run. Env entries are "KEY=value" and may
// contain secrets; they are never included in error messages.
type Command struct {
	Name  string
	Args  []string
	Env   []string
	Stdin io.Reader
}

// Result is the outcome of a finished process.
type Result struct {
	Stdout     string
	Stderr     string // tail of stderr, bounded
	ExitCode   int
	ErrorLines int // stderr lines that look like SQL client errors
}

// Runner executes commands. A non-zero exit code is reported in Result, not
// as an error; err is non-nil only if the process could not run to completion.
type Runner interface {
	Run(ctx context.Context, c Command) (Result, error)
}

// OS is the Runner backed by os/exec.
type OS struct{}

const maxCapture = 64 << 10

// Run implements Runner.
func (OS) Run(ctx context.Context, c Command) (Result, error) {
	cmd := exec.CommandContext(ctx, c.Name, c.Args...)
	cmd.Env = append(os.Environ(), c.Env...)
	cmd.Stdin = c.Stdin
	cmd.WaitDelay = 10 * time.Second
	var stdout bytes.Buffer
	stderr := &tailWriter{max: maxCapture}
	cmd.Stdout = &limitWriter{w: &stdout, max: maxCapture}
	cmd.Stderr = stderr

	err := cmd.Run()
	tail := stderr.String() // flushes the final partial line before counting
	res := Result{Stdout: stdout.String(), Stderr: tail, ErrorLines: stderr.errLines}
	if err == nil {
		return res, nil
	}
	if ee, ok := err.(*exec.ExitError); ok && ctx.Err() == nil {
		res.ExitCode = ee.ExitCode()
		return res, nil
	}
	if ctx.Err() != nil {
		return res, fmt.Errorf("%s: %w", c.Name, ctx.Err())
	}
	return res, fmt.Errorf("running %s: %w", c.Name, err)
}

// LastLine returns the last non-empty line of s, trimmed.
func LastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// Redact replaces every non-empty secret in s with "***".
func Redact(s string, secrets ...string) string {
	for _, sec := range secrets {
		if sec != "" {
			s = strings.ReplaceAll(s, sec, "***")
		}
	}
	return s
}

var (
	urlCredsRe   = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://[^:/?#@\s]*):[^@/\s]*@`)
	mysqlCredsRe = regexp.MustCompile(`([^\s:/@]+):[^@\s]*@(tcp|unix)\(`)
)

// RedactCredentials masks passwords embedded in connection strings
// (scheme://user:pass@host and go-sql-driver user:pass@tcp(...)) anywhere in s.
// It is a safety net for text that ends up in reports, logs and job summaries.
func RedactCredentials(s string) string {
	s = urlCredsRe.ReplaceAllString(s, "$1:***@")
	return mysqlCredsRe.ReplaceAllString(s, "$1:***@$2(")
}

type limitWriter struct {
	w    io.Writer
	max  int
	seen int
}

func (l *limitWriter) Write(p []byte) (int, error) {
	if room := l.max - l.seen; room > 0 {
		n := min(room, len(p))
		l.w.Write(p[:n]) //nolint:errcheck // bytes.Buffer never fails
		l.seen += n
	}
	return len(p), nil
}

// tailWriter keeps the last max bytes and counts SQL-client error lines.
type tailWriter struct {
	max      int
	buf      []byte
	partial  []byte
	errLines int
}

func (t *tailWriter) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if len(t.buf) > t.max {
		t.buf = t.buf[len(t.buf)-t.max:]
	}
	data := append(t.partial, p...)
	for {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			break
		}
		if IsErrorLine(string(data[:i])) {
			t.errLines++
		}
		data = data[i+1:]
	}
	t.partial = append([]byte(nil), data...)
	if len(t.partial) > 8192 {
		t.partial = t.partial[:0]
	}
	return len(p), nil
}

func (t *tailWriter) String() string {
	if len(t.partial) > 0 && IsErrorLine(string(t.partial)) {
		t.errLines++
		t.partial = nil
	}
	return string(t.buf)
}

// IsErrorLine reports whether a psql/mysql stderr line is an SQL error.
// Missing-role errors (from OWNER TO / GRANT in plain pg_dump output) are not
// counted: the throwaway database has no application roles, and the custom
// format path ignores ownership too (pg_restore --no-owner --no-acl).
func IsErrorLine(line string) bool {
	if !strings.Contains(line, "ERROR:") && !strings.HasPrefix(line, "ERROR ") {
		return false
	}
	return !missingRoleRe.MatchString(line)
}

// Benign in a throwaway restore target: ownership/grants for roles that only
// exist in production, and session settings a newer pg_dump emits that an
// older server does not know.
var missingRoleRe = regexp.MustCompile(`ERROR:\s+(role ".*" does not exist|unrecognized configuration parameter "[a-z_]+")`)
