package engine

import (
	"context"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/restoreproof/runner/internal/execx"
	"github.com/restoreproof/runner/internal/target"
)

// MySQL implements Engine for MySQL.
type MySQL struct{}

var mysqlDialect = dialect{
	// MySQL 8 caches information_schema.tables statistics for 24h, so a freshly
	// restored database would report table_rows of 0/NULL. Ignored on 5.7.
	prepare: "SET SESSION information_schema_stats_expiry = 0",
	tablesSQL: `SELECT CONCAT(table_schema, '.', table_name), COALESCE(table_rows, 0)
FROM information_schema.tables
WHERE table_type = 'BASE TABLE' AND table_schema NOT IN ('mysql','sys','information_schema','performance_schema')
ORDER BY 2 DESC, 1`,
	quote: quoteBacktick,
}

// DockerSpec implements Engine.
func (MySQL) DockerSpec(version, password string) target.Spec {
	return target.Spec{
		Image:         "mysql:" + version,
		Env:           []string{"MYSQL_ROOT_PASSWORD=" + password, "MYSQL_DATABASE=" + Database},
		ContainerPort: "3306",
	}
}

// DSN implements Engine (go-sql-driver format).
func (MySQL) DSN(addr, password string) string {
	c := mysql.NewConfig()
	c.User, c.Passwd, c.Net, c.Addr, c.DBName = "root", password, "tcp", addr, Database
	return c.FormatDSN()
}

// Open implements Engine.
func (MySQL) Open(ctx context.Context, dsn string) (DB, error) {
	return connect(ctx, "mysql", dsn, mysqlDialect, ReadyTimeout, time.Second)
}

// Restore implements Engine.
func (MySQL) Restore(ctx context.Context, r execx.Runner, t *target.Target, backup io.Reader, _ string) (RestoreResult, error) {
	args, env, err := mysqlClientArgs(t)
	if err != nil {
		return RestoreResult{}, err
	}
	c := execx.Command{Name: "mysql", Args: args, Env: env, Stdin: backup}
	return run(ctx, r, t, c, "mysql", func(res execx.Result) (bool, string) {
		if res.ExitCode != 0 {
			return false, fmt.Sprintf("mysql exit %d: %s", res.ExitCode, execx.LastLine(res.Stderr))
		}
		return true, "mysql exit 0"
	})
}

// mysqlClientArgs builds client flags; the password travels via MYSQL_PWD.
func mysqlClientArgs(t *target.Target) (args, env []string, err error) {
	if t.InContainer() {
		return []string{"-uroot", "--default-character-set=utf8mb4", Database}, []string{"MYSQL_PWD=" + t.Password}, nil
	}
	cfg, err := mysql.ParseDSN(t.DSN)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid %s for mysql (expected go-sql-driver format user:pass@tcp(host:port)/db)", target.DSNEnv)
	}
	args = []string{"-u" + cfg.User, "--default-character-set=utf8mb4"}
	if cfg.Net == "tcp" || cfg.Net == "" {
		host, port, splitErr := net.SplitHostPort(cfg.Addr)
		if splitErr != nil {
			host, port = cfg.Addr, "3306"
		}
		args = append(args, "-h"+host, "-P"+port, "--protocol=tcp")
	} else if cfg.Net == "unix" {
		args = append(args, "-S"+cfg.Addr, "--protocol=socket")
	}
	if cfg.DBName != "" {
		args = append(args, cfg.DBName)
	}
	return args, []string{"MYSQL_PWD=" + cfg.Passwd}, nil
}
