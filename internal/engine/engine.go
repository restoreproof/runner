// Package engine implements restore and inspection for each database engine.
package engine

import (
	"context"
	"fmt"
	"io"

	"github.com/restoreproof/runner/internal/check"
	"github.com/restoreproof/runner/internal/config"
	"github.com/restoreproof/runner/internal/execx"
	"github.com/restoreproof/runner/internal/target"
)

// Database is the name of the database created in the throwaway instance.
const Database = "restoreproof"

// RestoreResult summarises a restore attempt.
type RestoreResult struct {
	OK     bool
	Detail string
}

// DB is a connected, ready database that can be inspected.
type DB interface {
	check.Inspector
	Close() error
}

// Engine knows how to start, restore into, and inspect one database engine.
type Engine interface {
	// DockerSpec describes the throwaway container for version.
	DockerSpec(version, password string) target.Spec
	// DSN is the host-side connection string for a docker target.
	DSN(addr, password string) string
	// Restore streams backup into t using the engine's client tools.
	Restore(ctx context.Context, r execx.Runner, t *target.Target, backup io.Reader, format string) (RestoreResult, error)
	// Open connects to dsn, waiting until the server accepts connections.
	Open(ctx context.Context, dsn string) (DB, error)
}

// For returns the Engine for a config engine name.
func For(name string) (Engine, error) {
	switch name {
	case config.Postgres:
		return Postgres{}, nil
	case config.MySQL:
		return MySQL{}, nil
	}
	return nil, fmt.Errorf("unsupported engine %q", name)
}

// run executes c next to the target and converts the outcome to a RestoreResult
// using okFn to interpret the finished process.
func run(ctx context.Context, r execx.Runner, t *target.Target, c execx.Command, tool string, okFn func(execx.Result) (bool, string)) (RestoreResult, error) {
	res, err := r.Run(ctx, t.Wrap(c))
	if err != nil {
		return RestoreResult{}, fmt.Errorf("%s: %w", tool, err)
	}
	ok, detail := okFn(res)
	_, dsnPassword := splitPGPassword(t.DSN)
	return RestoreResult{OK: ok, Detail: execx.RedactCredentials(execx.Redact(detail, t.Password, t.DSN, dsnPassword))}, nil
}
