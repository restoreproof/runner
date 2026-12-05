// Package target provisions the throwaway database a backup is restored into.
package target

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/restoreproof/runner/internal/execx"
)

// DSNEnv names the environment variable that selects an existing database
// (Kubernetes sidecar mode) instead of starting a docker container.
const DSNEnv = "RESTOREPROOF_TARGET_DSN"

// Target is a database that backups can be restored into.
type Target struct {
	// DSN connects from this process. It contains a secret; never log it.
	DSN string
	// Addr is host:port of the database as seen from this process (docker mode).
	Addr string
	// Container is the docker container ID, empty in DSN mode.
	Container string
	// Password is the generated password (docker mode), for redaction.
	Password string

	stop func(context.Context) error
}

// InContainer reports whether client tools run via docker exec.
func (t *Target) InContainer() bool { return t.Container != "" }

// Wrap rewrites c so that it executes next to the database: inside the
// container in docker mode, unchanged on the host otherwise. Environment
// values stay out of argv by being forwarded by name.
func (t *Target) Wrap(c execx.Command) execx.Command {
	if !t.InContainer() {
		return c
	}
	args := []string{"exec", "-i"}
	for _, kv := range c.Env {
		for i := 0; i < len(kv); i++ {
			if kv[i] == '=' {
				args = append(args, "-e", kv[:i])
				break
			}
		}
	}
	args = append(args, t.Container, c.Name)
	args = append(args, c.Args...)
	return execx.Command{Name: "docker", Args: args, Env: c.Env, Stdin: c.Stdin}
}

// Close stops and removes the database. Safe to call more than once.
func (t *Target) Close() error {
	if t.stop == nil {
		return nil
	}
	stop := t.stop
	t.stop = nil
	// Use a fresh context: cleanup must run even after cancellation.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return stop(ctx)
}

// FromEnv returns a Target for RESTOREPROOF_TARGET_DSN, or nil if unset.
func FromEnv() *Target {
	if dsn := os.Getenv(DSNEnv); dsn != "" {
		return &Target{DSN: dsn}
	}
	return nil
}

func errorf(format string, a ...any) error { return fmt.Errorf("target: "+format, a...) }
