package engine

import (
	"context"
	"strings"
	"testing"

	"github.com/restoreproof/runner/internal/execx"
	"github.com/restoreproof/runner/internal/target"
)

type fakeRunner struct {
	got execx.Command
	res execx.Result
}

func (f *fakeRunner) Run(_ context.Context, c execx.Command) (execx.Result, error) {
	f.got = c
	return f.res, nil
}

func docker() *target.Target {
	return &target.Target{Container: "cid", Password: "pw123", DSN: "postgres://postgres:pw123@127.0.0.1:5000/restoreproof"}
}

func TestPostgresCustomInContainer(t *testing.T) {
	fr := &fakeRunner{}
	res, err := Postgres{}.Restore(context.Background(), fr, docker(), strings.NewReader("x"), "custom")
	if err != nil || !res.OK || res.Detail != "pg_restore exit 0" {
		t.Fatalf("%+v %v", res, err)
	}
	if fr.got.Name != "docker" || strings.Join(fr.got.Args, " ") != "exec -i cid pg_restore --no-owner --no-acl -U postgres -d restoreproof" {
		t.Errorf("%s %v", fr.got.Name, fr.got.Args)
	}
}

func TestPostgresCustomDSNMode(t *testing.T) {
	fr := &fakeRunner{res: execx.Result{ExitCode: 1, Stderr: "pg_restore: error: boom pw123\n"}}
	// DSN mode: Password is empty; the secret only lives inside the DSN.
	tg := &target.Target{DSN: "postgres://u:pw123@h/db"}
	res, _ := Postgres{}.Restore(context.Background(), fr, tg, strings.NewReader("x"), "custom")
	if res.OK || strings.Contains(res.Detail, "pw123") || !strings.Contains(res.Detail, "exit 1") {
		t.Errorf("%+v", res)
	}
	if fr.got.Name != "pg_restore" || fr.got.Args[len(fr.got.Args)-1] != "postgres://u@h/db" {
		t.Errorf("password must not be in argv: %v", fr.got.Args)
	}
	if len(fr.got.Env) != 1 || fr.got.Env[0] != "PGPASSWORD=pw123" {
		t.Errorf("env %v", fr.got.Env)
	}
	fr.res = execx.Result{}
	Postgres{}.Restore(context.Background(), fr, tg, strings.NewReader("x"), "plain")
	if fr.got.Name != "psql" || strings.Contains(strings.Join(fr.got.Args, " "), "pw123") || len(fr.got.Env) != 1 {
		t.Errorf("psql: %v %v", fr.got.Args, fr.got.Env)
	}
	if d, pw := splitPGPassword("host=h password=x"); d != "host=h password=x" || pw != "" {
		t.Errorf("non-URL DSN must be left alone: %q %q", d, pw)
	}
}

func TestPostgresPlainCountsErrors(t *testing.T) {
	fr := &fakeRunner{res: execx.Result{ErrorLines: 2, Stderr: "psql:<stdin>:3: ERROR:  boom\n"}}
	res, _ := Postgres{}.Restore(context.Background(), fr, docker(), strings.NewReader("x"), "plain")
	if res.OK || !strings.Contains(res.Detail, "2 SQL errors") {
		t.Errorf("%+v", res)
	}
	if !strings.Contains(strings.Join(fr.got.Args, " "), "ON_ERROR_STOP=0") {
		t.Errorf("%v", fr.got.Args)
	}
	fr.res = execx.Result{}
	if res, _ = (Postgres{}).Restore(context.Background(), fr, docker(), strings.NewReader("x"), "plain"); !res.OK {
		t.Errorf("%+v", res)
	}
}

func TestMySQLRestore(t *testing.T) {
	fr := &fakeRunner{}
	res, err := MySQL{}.Restore(context.Background(), fr, docker(), strings.NewReader("x"), "plain")
	if err != nil || !res.OK {
		t.Fatalf("%+v %v", res, err)
	}
	if strings.Contains(strings.Join(fr.got.Args, " "), "pw123") {
		t.Error("password in argv")
	}
	if len(fr.got.Env) != 1 || fr.got.Env[0] != "MYSQL_PWD=pw123" {
		t.Errorf("env %v", fr.got.Env)
	}

	tg := &target.Target{DSN: "app:s3cret@tcp(db.internal:3307)/shop"}
	args, env, err := mysqlClientArgs(tg)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, " ")
	for _, want := range []string{"-uapp", "-hdb.internal", "-P3307", "shop"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %s in %s", want, joined)
		}
	}
	if env[0] != "MYSQL_PWD=s3cret" || strings.Contains(joined, "s3cret") {
		t.Error("password handling wrong")
	}
	args, _, err = mysqlClientArgs(&target.Target{DSN: "root:pw@unix(/run/mysqld/mysqld.sock)/shop"})
	if err != nil || !strings.Contains(strings.Join(args, " "), "-S/run/mysqld/mysqld.sock") {
		t.Errorf("unix socket DSN must pass -S: %v %v", args, err)
	}
	if _, _, err := mysqlClientArgs(&target.Target{DSN: "not a dsn"}); err == nil || strings.Contains(err.Error(), "not a dsn") {
		t.Errorf("expected sanitized parse error, got %v", err)
	}
}

func TestDSNs(t *testing.T) {
	if got := (Postgres{}).DSN("127.0.0.1:5000", "p/w"); got != "postgres://postgres:p%2Fw@127.0.0.1:5000/restoreproof?sslmode=disable" {
		t.Error(got)
	}
	if got := (MySQL{}).DSN("127.0.0.1:5000", "pw"); got != "root:pw@tcp(127.0.0.1:5000)/restoreproof" {
		t.Error(got)
	}
}

func TestQualify(t *testing.T) {
	if got := qualify("public.users", quoteDouble); got != `"public"."users"` {
		t.Error(got)
	}
	if got := qualify("users", quoteBacktick); got != "`users`" {
		t.Error(got)
	}
	if got := qualify(`a"b.c`, quoteDouble); got != `"a""b"."c"` {
		t.Error(got)
	}
}

func TestScalarString(t *testing.T) {
	cases := []struct {
		in   any
		want string
	}{{true, "true"}, {false, "false"}, {int64(3), "3"}, {[]byte("t"), "t"}, {nil, "NULL"}}
	for _, tc := range cases {
		if got := scalarString(tc.in); got != tc.want {
			t.Errorf("%v -> %q want %q", tc.in, got, tc.want)
		}
	}
}

func TestFor(t *testing.T) {
	if _, err := For("postgres"); err != nil {
		t.Error(err)
	}
	if _, err := For("mysql"); err != nil {
		t.Error(err)
	}
	if _, err := For("x"); err == nil {
		t.Error("expected error")
	}
}

func TestPostgresCustomBenignErrorsPass(t *testing.T) {
	fr := &fakeRunner{res: execx.Result{ExitCode: 1, ErrorLines: 0, Stderr: "pg_restore: warning: errors ignored on restore: 1\n"}}
	res, _ := Postgres{}.Restore(context.Background(), fr, docker(), strings.NewReader("x"), "custom")
	if !res.OK {
		t.Fatal("exit 1 with only benign errors should pass")
	}
	fr = &fakeRunner{res: execx.Result{ExitCode: 1, ErrorLines: 1, Stderr: "ERROR: relation x does not exist\n"}}
	res, _ = Postgres{}.Restore(context.Background(), fr, docker(), strings.NewReader("x"), "custom")
	if res.OK {
		t.Fatal("real errors must fail")
	}
}
