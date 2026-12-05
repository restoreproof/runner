package target

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/restoreproof/runner/internal/execx"
)

// Spec describes the database container to start.
type Spec struct {
	Image string
	// Env are KEY=value pairs; values are passed via the process environment,
	// not argv, so they do not show up in `ps`.
	Env []string
	// ContainerPort is the port to publish on 127.0.0.1, e.g. "5432".
	ContainerPort string
	// Args are appended after the image (server flags).
	Args []string
}

// RandomPassword returns a 24-byte hex secret.
func RandomPassword() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// StartDocker runs the container detached on a random localhost port.
func StartDocker(ctx context.Context, r execx.Runner, s Spec, password string) (*Target, error) {
	suffix, err := RandomPassword()
	if err != nil {
		return nil, err
	}
	// A known name lets us remove the container even when `docker run` itself
	// fails or is interrupted (e.g. SIGTERM during an image pull) after the
	// container was created but before its ID was printed.
	name := "restoreproof-" + suffix[:16]
	removeByName := func() {
		cctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		r.Run(cctx, execx.Command{Name: "docker", Args: []string{"rm", "-f", name}}) //nolint:errcheck // best effort
	}
	args := []string{"run", "--rm", "-d", "--name", name, "-p", "127.0.0.1::" + s.ContainerPort}
	for _, kv := range s.Env {
		args = append(args, "-e", strings.SplitN(kv, "=", 2)[0])
	}
	args = append(args, s.Image)
	args = append(args, s.Args...)

	res, err := r.Run(ctx, execx.Command{Name: "docker", Args: args, Env: s.Env})
	if err != nil {
		removeByName()
		return nil, errorf("docker run: %v", err)
	}
	if res.ExitCode != 0 {
		removeByName()
		return nil, errorf("docker run %s failed: %s", s.Image, execx.Redact(execx.LastLine(res.Stderr), password))
	}
	id := strings.TrimSpace(res.Stdout)
	if id == "" {
		removeByName()
		return nil, errorf("docker run returned no container id")
	}
	t := &Target{Container: id, Password: password}
	t.stop = func(ctx context.Context) error {
		_, err := r.Run(ctx, execx.Command{Name: "docker", Args: []string{"rm", "-f", id}})
		return err
	}

	pr, err := r.Run(ctx, execx.Command{Name: "docker", Args: []string{"port", id, s.ContainerPort + "/tcp"}})
	if err == nil && pr.ExitCode != 0 {
		err = fmt.Errorf("exit %d: %s", pr.ExitCode, execx.LastLine(pr.Stderr))
	}
	if err != nil {
		t.Close()
		return nil, errorf("docker port: %v", err)
	}
	addr, err := ParsePort(pr.Stdout)
	if err != nil {
		t.Close()
		return nil, err
	}
	t.Addr = addr
	return t, nil
}

// ParsePort extracts a 127.0.0.1 (or first) host:port from `docker port` output.
func ParsePort(out string) (string, error) {
	var first string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "127.0.0.1:") {
			return line, nil
		}
		if first == "" {
			first = line
		}
	}
	if first == "" {
		return "", errorf("could not determine published port from %q", strings.TrimSpace(out))
	}
	// e.g. "0.0.0.0:49153" or "[::]:49153": connect via loopback instead.
	i := strings.LastIndex(first, ":")
	return "127.0.0.1:" + first[i+1:], nil
}
