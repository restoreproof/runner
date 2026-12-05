package target

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/restoreproof/runner/internal/execx"
)

func TestParsePort(t *testing.T) {
	tests := map[string]string{
		"127.0.0.1:49153\n":         "127.0.0.1:49153",
		"0.0.0.0:5000\n[::]:5000\n": "127.0.0.1:5000",
		"[::]:6000":                 "127.0.0.1:6000",
		"0.0.0.0:1\n127.0.0.1:2\n":  "127.0.0.1:2",
	}
	for in, want := range tests {
		got, err := ParsePort(in)
		if err != nil || got != want {
			t.Errorf("ParsePort(%q)=%q,%v want %q", in, got, err, want)
		}
	}
	if _, err := ParsePort("  \n"); err == nil {
		t.Error("expected error on empty output")
	}
}

func TestWrap(t *testing.T) {
	c := execx.Command{Name: "psql", Args: []string{"-d", "x"}, Env: []string{"MYSQL_PWD=s3cret"}}
	host := (&Target{}).Wrap(c)
	if host.Name != "psql" {
		t.Errorf("host mode must not wrap: %+v", host)
	}
	w := (&Target{Container: "abc"}).Wrap(c)
	want := []string{"exec", "-i", "-e", "MYSQL_PWD", "abc", "psql", "-d", "x"}
	if w.Name != "docker" || !reflect.DeepEqual(w.Args, want) {
		t.Errorf("got %s %v", w.Name, w.Args)
	}
	if strings.Contains(strings.Join(w.Args, " "), "s3cret") {
		t.Error("secret leaked into argv")
	}
}

type fakeRunner struct {
	calls []execx.Command
	out   map[string]execx.Result
}

func (f *fakeRunner) Run(_ context.Context, c execx.Command) (execx.Result, error) {
	f.calls = append(f.calls, c)
	return f.out[c.Args[0]], nil
}

func TestStartDockerAndClose(t *testing.T) {
	fr := &fakeRunner{out: map[string]execx.Result{
		"run":  {Stdout: "cid123\n"},
		"port": {Stdout: "127.0.0.1:50000\n"},
	}}
	tg, err := StartDocker(context.Background(), fr, Spec{Image: "postgres:16", Env: []string{"POSTGRES_PASSWORD=pw"}, ContainerPort: "5432"}, "pw")
	if err != nil {
		t.Fatal(err)
	}
	if tg.Addr != "127.0.0.1:50000" || tg.Container != "cid123" {
		t.Errorf("%+v", tg)
	}
	run := fr.calls[0]
	if strings.Contains(strings.Join(run.Args, " "), "=pw") {
		t.Error("password in argv")
	}
	tg.Close()
	tg.Close() // idempotent
	rm := 0
	for _, c := range fr.calls {
		if c.Args[0] == "rm" {
			rm++
		}
	}
	if rm != 1 {
		t.Errorf("expected exactly one docker rm, got %d", rm)
	}
}

func TestFromEnv(t *testing.T) {
	t.Setenv(DSNEnv, "")
	if FromEnv() != nil {
		t.Error("expected nil")
	}
	t.Setenv(DSNEnv, "postgres://x")
	if tg := FromEnv(); tg == nil || tg.InContainer() {
		t.Error("expected dsn target")
	}
}

type cancelledRunRunner struct{ calls []execx.Command }

func (f *cancelledRunRunner) Run(_ context.Context, c execx.Command) (execx.Result, error) {
	f.calls = append(f.calls, c)
	if c.Args[0] == "run" {
		return execx.Result{}, context.Canceled
	}
	return execx.Result{}, nil
}

func TestStartDockerInterruptedRunRemovesContainer(t *testing.T) {
	fr := &cancelledRunRunner{}
	if _, err := StartDocker(context.Background(), fr, Spec{Image: "postgres:16", ContainerPort: "5432"}, "pw"); err == nil {
		t.Fatal("expected error")
	}
	run := strings.Join(fr.calls[0].Args, " ")
	i := strings.Index(run, "--name restoreproof-")
	if i < 0 {
		t.Fatalf("container must be named: %s", run)
	}
	name := strings.Fields(run[i:])[1]
	if len(fr.calls) != 2 || strings.Join(fr.calls[1].Args, " ") != "rm -f "+name {
		t.Errorf("expected docker rm -f %s, got %v", name, fr.calls)
	}
}
