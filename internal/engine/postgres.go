package engine

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" database/sql driver

	"github.com/restoreproof/runner/internal/execx"
	"github.com/restoreproof/runner/internal/target"
)

// Postgres implements Engine for PostgreSQL.
type Postgres struct{}

var postgresDialect = dialect{
	prepare: "ANALYZE",
	tablesSQL: `SELECT n.nspname || '.' || c.relname, GREATEST(c.reltuples, 0)::bigint
FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind IN ('r','p') AND n.nspname NOT IN ('pg_catalog','information_schema') AND n.nspname NOT LIKE 'pg_toast%'
ORDER BY 2 DESC, 1`,
	quote: quoteDouble,
}

// DockerSpec implements Engine.
func (Postgres) DockerSpec(version, password string) target.Spec {
	return target.Spec{
		Image:         "postgres:" + version,
		Env:           []string{"POSTGRES_PASSWORD=" + password, "POSTGRES_DB=" + Database},
		ContainerPort: "5432",
		// Durability is irrelevant for a throwaway instance; speed matters for RTO.
		Args: []string{"-c", "fsync=off", "-c", "synchronous_commit=off", "-c", "full_page_writes=off"},
	}
}

// DSN implements Engine.
func (Postgres) DSN(addr, password string) string {
	u := url.URL{Scheme: "postgres", User: url.UserPassword("postgres", password), Host: addr, Path: "/" + Database, RawQuery: "sslmode=disable"}
	return u.String()
}

// Open implements Engine.
func (Postgres) Open(ctx context.Context, dsn string) (DB, error) {
	return connect(ctx, "pgx", dsn, postgresDialect, ReadyTimeout, time.Second)
}

// Restore implements Engine.
func (Postgres) Restore(ctx context.Context, r execx.Runner, t *target.Target, backup io.Reader, format string) (RestoreResult, error) {
	conn := []string{"-U", "postgres", "-d", Database} // container: local socket, trust auth
	var env []string
	if !t.InContainer() {
		// Keep the password out of argv (visible in ps / /proc): libpq reads PGPASSWORD.
		dsn, pw := splitPGPassword(t.DSN)
		conn = []string{"-d", dsn}
		if pw != "" {
			env = []string{"PGPASSWORD=" + pw}
		}
	}
	if format == "plain" {
		args := append([]string{"-X", "-q", "-v", "ON_ERROR_STOP=0"}, conn...)
		return run(ctx, r, t, execx.Command{Name: "psql", Args: args, Env: env, Stdin: backup}, "psql", func(res execx.Result) (bool, string) {
			switch {
			case res.ExitCode != 0:
				return false, fmt.Sprintf("psql exit %d: %s", res.ExitCode, execx.LastLine(res.Stderr))
			case res.ErrorLines > 0:
				return false, fmt.Sprintf("psql exit 0 with %d SQL errors, last: %s", res.ErrorLines, execx.LastLine(res.Stderr))
			}
			return true, "psql exit 0, 0 errors"
		})
	}
	args := append([]string{"--no-owner", "--no-acl"}, conn...)
	return run(ctx, r, t, execx.Command{Name: "pg_restore", Args: args, Env: env, Stdin: backup}, "pg_restore", func(res execx.Result) (bool, string) {
		switch {
		case res.ExitCode == 1 && res.ErrorLines == 0 && strings.Contains(res.Stderr, "errors ignored on restore"):
			// pg_restore exits 1 when it ignored errors. If every error was benign
			// (missing roles, settings unknown to an older server such as
			// transaction_timeout from a newer pg_dump), the data restored fine.
			return true, "pg_restore exit 1, only benign errors ignored (roles/settings)"
		case res.ExitCode != 0:
			return false, fmt.Sprintf("pg_restore exit %d (%d errors): %s", res.ExitCode, res.ErrorLines, execx.LastLine(res.Stderr))
		}
		return true, "pg_restore exit 0"
	})
}

// splitPGPassword removes the password from a postgres:// or postgresql:// URL
// DSN and returns it separately. Other DSN forms are returned unchanged.
func splitPGPassword(dsn string) (string, string) {
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.User == nil {
		return dsn, ""
	}
	pw, ok := u.User.Password()
	if !ok {
		return dsn, ""
	}
	u.User = url.User(u.User.Username())
	return u.String(), pw
}
