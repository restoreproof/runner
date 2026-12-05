package source

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"
)

// Command runs a shell command that writes the dump to stdout.
type Command struct {
	Cmd string
	// Now is overridable for tests.
	Now func() time.Time
}

// commandWaitDelay bounds how long Fetch waits for stdout/stderr to close
// after the shell exits or is killed. Without it, a child of the shell (e.g.
// pg_dump) that keeps the pipe open would block cancellation indefinitely.
var commandWaitDelay = 10 * time.Second

// Fetch implements Source.
func (s Command) Fetch(ctx context.Context) (*Backup, error) {
	cmd := exec.CommandContext(ctx, "sh", "-c", s.Cmd)
	var stderr tail
	cmd.Stderr = &stderr
	// Stdout goes through an io.Pipe (not an *os.File) so that exec copies it
	// in a goroutine that WaitDelay can cut off; StdoutPipe would leave the
	// read below blocked until every grandchild closed the descriptor.
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.WaitDelay = commandWaitDelay
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("starting source command: %w", err)
	}
	waitc := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		pw.CloseWithError(err) // EOF on success
		waitc <- err
	}()
	b, spoolErr := spool(pr, "")
	pr.CloseWithError(errors.New("spool stopped")) // unblock the copier if spool failed early
	waitErr := <-waitc
	if waitErr == nil && ctx.Err() != nil {
		waitErr = ctx.Err()
	}
	if waitErr != nil || spoolErr != nil {
		if b != nil {
			b.Close()
		}
		if waitErr != nil {
			return nil, fmt.Errorf("source command failed: %v: %s", waitErr, strings.TrimSpace(stderr.String()))
		}
		return nil, spoolErr
	}
	now := time.Now
	if s.Now != nil {
		now = s.Now
	}
	b.URI = "command://"
	b.CreatedAt = now().UTC()
	return b, nil
}

// tail keeps the last 2 KiB written.
type tail struct{ b []byte }

func (t *tail) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > 2048 {
		t.b = t.b[len(t.b)-2048:]
	}
	return len(p), nil
}
func (t *tail) String() string { return string(t.b) }
