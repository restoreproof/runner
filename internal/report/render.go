package report

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
)

// WriteText prints a readable summary of r.
func WriteText(w io.Writer, r *Report) {
	fmt.Fprintf(w, "\nDrill %s (%s %s): %s\n", r.Drill, r.Engine, r.EngineVersion, strings.ToUpper(r.Status))
	if b := r.Backup; b != nil {
		fmt.Fprintf(w, "  backup   %s (%d bytes, age %.1fh)\n", b.URI, b.SizeBytes, b.AgeHours)
	}
	fmt.Fprintf(w, "  restore  %.1fs\n", r.RestoreSeconds)
	if r.Error != "" {
		fmt.Fprintf(w, "  error    %s\n", r.Error)
	}
	if len(r.Checks) == 0 {
		return
	}
	tw := tabwriter.NewWriter(w, 2, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "  STATUS\tCHECK\tOBSERVED\tEXPECTED\tDETAIL")
	for _, c := range r.Checks {
		fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\n", strings.ToUpper(c.Status), c.Name, c.Observed, c.Expected, c.Detail)
	}
	tw.Flush()
}

// WriteMarkdown renders r as a GitHub job-summary section.
func WriteMarkdown(w io.Writer, r *Report) {
	icon := map[string]string{Passed: "✅", Failed: "❌", Error: "⚠️"}[r.Status]
	fmt.Fprintf(w, "### %s RestoreProof drill `%s` — %s\n\n", icon, r.Drill, r.Status)
	fmt.Fprintf(w, "Engine: %s %s · Restore time: %.1fs", r.Engine, r.EngineVersion, r.RestoreSeconds)
	if b := r.Backup; b != nil {
		fmt.Fprintf(w, " · Backup age: %.1fh · `%s`", b.AgeHours, b.URI)
	}
	fmt.Fprint(w, "\n\n")
	if r.Error != "" {
		fmt.Fprintf(w, "**Error:** %s\n\n", mdEscape(r.Error))
	}
	if len(r.Checks) == 0 {
		return
	}
	fmt.Fprintln(w, "| Status | Check | Observed | Expected | Detail |")
	fmt.Fprintln(w, "|---|---|---|---|---|")
	for _, c := range r.Checks {
		mark := "✅"
		if c.Status != Passed {
			mark = "❌"
		}
		fmt.Fprintf(w, "| %s | %s | %s | %s | %s |\n", mark, mdEscape(c.Name), mdEscape(c.Observed), mdEscape(c.Expected), mdEscape(c.Detail))
	}
	fmt.Fprintln(w)
}

func mdEscape(s string) string {
	s = strings.ReplaceAll(s, "|", "\\|")
	return strings.ReplaceAll(s, "\n", " ")
}
