package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/restoreproof/runner/internal/report"
)

// ReadyTimeout bounds how long Open waits for the database to accept connections.
const ReadyTimeout = 90 * time.Second

// dialect captures the SQL differences between engines.
type dialect struct {
	tablesSQL string
	prepare   string // optional statement run before listing (refresh stats)
	quote     func(ident string) string
}

type sqlDB struct {
	db *sql.DB
	d  dialect
}

// connect opens driver/dsn and retries Ping until ready or timeout.
func connect(ctx context.Context, driver, dsn string, d dialect, timeout, interval time.Duration) (DB, error) {
	db, err := sql.Open(driver, dsn)
	if err != nil {
		return nil, fmt.Errorf("opening database: %w", sanitize(err))
	}
	deadline := time.Now().Add(timeout)
	var last error
	for {
		pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		last = db.PingContext(pctx)
		cancel()
		if last == nil {
			return &sqlDB{db: db, d: d}, nil
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			db.Close()
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, fmt.Errorf("database not ready after %s: %w", timeout, sanitize(last))
		}
		select {
		case <-ctx.Done():
		case <-time.After(interval):
		}
	}
}

// sanitize drops driver errors' potential DSN echoes by keeping only the message tail.
func sanitize(err error) error {
	msg := err.Error()
	if i := strings.Index(msg, "://"); i >= 0 {
		return errors.New("connection failed (details hidden: may contain credentials)")
	}
	return err
}

func (s *sqlDB) Close() error { return s.db.Close() }

func (s *sqlDB) Tables(ctx context.Context) ([]report.Table, error) {
	// One connection, so session settings in prepare apply to the listing.
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing tables: %w", err)
	}
	defer conn.Close()
	if s.d.prepare != "" {
		_, _ = conn.ExecContext(ctx, s.d.prepare) // best effort
	}
	rows, err := conn.QueryContext(ctx, s.d.tablesSQL)
	if err != nil {
		return nil, fmt.Errorf("listing tables: %w", err)
	}
	defer rows.Close()
	out := []report.Table{}
	for rows.Next() {
		var t report.Table
		if err := rows.Scan(&t.Name, &t.Rows); err != nil {
			return nil, fmt.Errorf("listing tables: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *sqlDB) Count(ctx context.Context, table string) (int64, error) {
	if strings.TrimSpace(table) == "" {
		return 0, errors.New("empty table name")
	}
	var n int64
	q := "SELECT count(*) FROM " + qualify(table, s.d.quote)
	if err := s.db.QueryRowContext(ctx, q).Scan(&n); err != nil {
		return 0, fmt.Errorf("counting rows: %w", err)
	}
	return n, nil
}

func (s *sqlDB) Scalar(ctx context.Context, query string) (string, error) {
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return "", err
	}
	if len(cols) != 1 {
		return "", fmt.Errorf("query must return a single column, got %d", len(cols))
	}
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return "", err
		}
		return "", errors.New("query returned no rows")
	}
	var v any
	if err := rows.Scan(&v); err != nil {
		return "", err
	}
	if rows.Next() {
		return "", errors.New("query must return a single row, got more")
	}
	return scalarString(v), rows.Err()
}

func scalarString(v any) string {
	switch x := v.(type) {
	case nil:
		return "NULL"
	case []byte:
		return string(x)
	case bool:
		if x {
			return "true"
		}
		return "false"
	default:
		return fmt.Sprint(x)
	}
}

// qualify quotes "schema.table" (split on the first dot) or a bare table name.
func qualify(name string, quote func(string) string) string {
	if i := strings.Index(name, "."); i > 0 {
		return quote(name[:i]) + "." + quote(name[i+1:])
	}
	return quote(name)
}

func quoteDouble(s string) string   { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }
func quoteBacktick(s string) string { return "`" + strings.ReplaceAll(s, "`", "``") + "`" }
