// Command restoreproof runs backup restore drills and reports the results.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/restoreproof/runner/internal/config"
	"github.com/restoreproof/runner/internal/drill"
	"github.com/restoreproof/runner/internal/report"
	"github.com/restoreproof/runner/internal/target"
)

// version is set at build time via -ldflags "-X main.version=...".
var version = "dev"

// Exit codes.
const (
	exitOK     = 0
	exitFailed = 1
	exitUsage  = 2
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

const usage = `restoreproof - prove that your backups restore

Usage:
  restoreproof drill    [--config restoreproof.yml] [--drill NAME] [--no-report] [--output report.json]
  restoreproof validate [--config restoreproof.yml]
  restoreproof version

Environment:
  RESTOREPROOF_API_KEY      report results to RestoreProof (omit to run locally)
  RESTOREPROOF_API_URL      API base URL (default ` + report.DefaultAPIURL + `)
  RESTOREPROOF_TARGET_DSN   restore into this database instead of starting docker
`

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	switch args[0] {
	case "drill":
		return cmdDrill(ctx, args[1:], stdout, stderr)
	case "validate":
		return cmdValidate(args[1:], stdout, stderr)
	case "version", "--version", "-v":
		fmt.Fprintf(stdout, "restoreproof %s\n", version)
		return exitOK
	case "help", "--help", "-h":
		fmt.Fprint(stdout, usage)
		return exitOK
	}
	fmt.Fprintf(stderr, "unknown command %q\n\n%s", args[0], usage)
	return exitUsage
}

func cmdValidate(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("validate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("config", "restoreproof.yml", "path to config file")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	cfg, err := config.Load(*path)
	if err != nil {
		fmt.Fprintf(stderr, "invalid config %s:\n%v\n", *path, err)
		return exitUsage
	}
	fmt.Fprintf(stdout, "%s is valid: %d drill(s)\n", *path, len(cfg.Drills))
	return exitOK
}

func cmdDrill(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("drill", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("config", "restoreproof.yml", "path to config file")
	name := fs.String("drill", "", "run only the drill with this name")
	noReport := fs.Bool("no-report", false, "do not send results to the RestoreProof API")
	output := fs.String("output", "", "write the JSON report to this file")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	cfg, err := config.Load(*path)
	if err != nil {
		fmt.Fprintf(stderr, "invalid config %s:\n%v\n", *path, err)
		return exitUsage
	}
	drills, err := cfg.Select(*name)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitUsage
	}
	if len(drills) > 1 && os.Getenv(target.DSNEnv) != "" {
		// Every drill would restore into the same database, so later drills
		// would see (and could pass on) the tables restored by earlier ones.
		fmt.Fprintf(stderr, "%s restores into one existing database: run one drill per invocation with --drill NAME (config has %d)\n", target.DSNEnv, len(drills))
		return exitUsage
	}

	logf := func(format string, a ...any) { fmt.Fprintf(stderr, format+"\n", a...) }
	runner := drill.NewRunner(report.DetectEnvironment(os.Getenv, version), logf)
	apiKey := os.Getenv("RESTOREPROOF_API_KEY")
	if apiKey == "" && !*noReport {
		logf("RESTOREPROOF_API_KEY not set: running locally, results will not be reported")
	}

	code := exitOK
	var reports []*report.Report
	for _, d := range drills {
		rep := runner.Run(ctx, d)
		reports = append(reports, rep)
		report.WriteText(stdout, rep)
		writeStepSummary(rep, logf)
		if rep.Status != report.Passed {
			code = exitFailed
		}
		if apiKey != "" && !*noReport {
			if err := send(ctx, apiKey, rep, stdout, logf); errors.Is(err, report.ErrUnauthorized) && code == exitOK {
				code = exitUsage
			}
		}
	}
	if *output != "" {
		if err := writeJSON(*output, reports); err != nil {
			fmt.Fprintf(stderr, "writing %s: %v\n", *output, err)
			return exitUsage
		}
	}
	return code
}

// send reports rep. Only a rejected API key is returned as an error that
// affects the exit code; other problems are warnings.
func send(ctx context.Context, key string, rep *report.Report, stdout io.Writer, logf func(string, ...any)) error {
	url := os.Getenv("RESTOREPROOF_API_URL")
	if url == "" {
		url = report.DefaultAPIURL
	}
	res, err := (&report.Client{BaseURL: url, APIKey: key}).Send(ctx, rep)
	switch {
	case errors.Is(err, report.ErrUnauthorized):
		logf("error: %v", err)
	case err != nil:
		logf("warning: could not report drill %s: %v", rep.Drill, err)
	case res.URL != "":
		fmt.Fprintf(stdout, "  reported: %s\n", res.URL)
	default:
		fmt.Fprintf(stdout, "  reported (%s)\n", res.ID)
	}
	return err
}

// writeStepSummary appends markdown to $GITHUB_STEP_SUMMARY when running in Actions.
func writeStepSummary(rep *report.Report, logf func(string, ...any)) {
	path := os.Getenv("GITHUB_STEP_SUMMARY")
	if path == "" {
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o644)
	if err != nil {
		logf("warning: writing job summary: %v", err)
		return
	}
	defer f.Close()
	report.WriteMarkdown(f, rep)
}

// writeJSON writes one report as an object, several as an array.
func writeJSON(path string, reports []*report.Report) error {
	var v any = reports
	if len(reports) == 1 {
		v = reports[0]
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}
