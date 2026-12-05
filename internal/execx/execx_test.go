package execx

import (
	"context"
	"strings"
	"testing"
)

func TestOSRunCapturesExitAndErrorLines(t *testing.T) {
	c := Command{Name: "sh", Args: []string{"-c", `cat >/dev/null; echo out; echo "psql:<stdin>:1: ERROR:  x" >&2; echo 'ERROR 1064 (42000): y' >&2; echo -n 'ERROR: tail' >&2; exit 3`}, Stdin: strings.NewReader("data")}
	res, err := OS{}.Run(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 3 || strings.TrimSpace(res.Stdout) != "out" || res.ErrorLines != 3 {
		t.Errorf("%+v", res)
	}
}

func TestOSRunMissingBinary(t *testing.T) {
	if _, err := (OS{}).Run(context.Background(), Command{Name: "definitely-not-a-binary-xyz"}); err == nil {
		t.Error("expected error")
	}
}

func TestRedactAndLastLine(t *testing.T) {
	if got := Redact("a pw b pw", "pw", ""); got != "a *** b ***" {
		t.Error(got)
	}
	if got := LastLine("one\ntwo\n\n"); got != "two" {
		t.Error(got)
	}
}

func TestRedactCredentials(t *testing.T) {
	cases := map[string]string{
		"connect postgres://app:s3cr%40t@db:5432/x failed": "connect postgres://app:***@db:5432/x failed",
		"mysql://root:pw@h/db":                             "mysql://root:***@h/db",
		"dsn root:hunter2@tcp(127.0.0.1:3306)/db":          "dsn root:***@tcp(127.0.0.1:3306)/db",
		"https://example.com/a@b":                          "https://example.com/a@b",
		"no secrets here":                                  "no secrets here",
	}
	for in, want := range cases {
		if got := RedactCredentials(in); got != want {
			t.Errorf("RedactCredentials(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIsErrorLineIgnoresMissingRoles(t *testing.T) {
	if IsErrorLine(`psql:<stdin>:40: ERROR:  role "app_owner" does not exist`) {
		t.Error("missing role (OWNER TO) must not count as a restore error")
	}
	if !IsErrorLine(`psql:<stdin>:41: ERROR:  relation "users" does not exist`) {
		t.Error("real errors must count")
	}
}

func TestIsErrorLineIgnoresUnknownSettings(t *testing.T) {
	if IsErrorLine(`pg_restore: error: could not execute query: ERROR:  unrecognized configuration parameter "transaction_timeout"`) {
		t.Fatal("unknown setting from newer pg_dump must be benign")
	}
}
