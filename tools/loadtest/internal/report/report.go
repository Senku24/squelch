// Package report builds the pass/fail report every load test writes: report.json for
// machines and summary.txt for people.
package report

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"
)

// Check is one SLO assertion.
type Check struct {
	Name      string  `json:"name"`
	Observed  float64 `json:"observed"`
	Op        string  `json:"op"` // "<=" or ">="
	Threshold float64 `json:"threshold"`
	Unit      string  `json:"unit,omitempty"`
	Pass      bool    `json:"pass"`
	Source    string  `json:"source,omitempty"` // where the threshold comes from (docs/BACKEND.md §7, ACCEPTANCE C8, ...)
	Skipped   bool    `json:"skipped,omitempty"`
	Note      string  `json:"note,omitempty"`
}

// AtMost builds a "observed <= threshold" check.
func AtMost(name string, observed, threshold float64, unit, source string) Check {
	return Check{Name: name, Observed: observed, Op: "<=", Threshold: threshold, Unit: unit, Source: source, Pass: observed <= threshold}
}

// AtLeast builds a "observed >= threshold" check.
func AtLeast(name string, observed, threshold float64, unit, source string) Check {
	return Check{Name: name, Observed: observed, Op: ">=", Threshold: threshold, Unit: unit, Source: source, Pass: observed >= threshold}
}

// Skip records a check that could not be evaluated (for example server metrics not given).
func Skip(name, note string) Check { return Check{Name: name, Skipped: true, Pass: true, Note: note} }

// Report is the full result of one run.
type Report struct {
	Tool     string         `json:"tool"`
	Started  time.Time      `json:"started"`
	Duration string         `json:"duration"`
	Config   any            `json:"config"`
	Results  any            `json:"results"`
	Checks   []Check        `json:"checks"`
	Pass     bool           `json:"pass"`
	Notes    []string       `json:"notes,omitempty"`
	Extra    map[string]any `json:"extra,omitempty"`
}

// Finalize sets Pass from the checks.
func (r *Report) Finalize() {
	r.Pass = true
	for _, c := range r.Checks {
		if !c.Pass {
			r.Pass = false
		}
	}
}

// WriteText renders the checks as a table.
func (r *Report) WriteText(w io.Writer, results string) {
	verdict := "PASS"
	if !r.Pass {
		verdict = "FAIL"
	}
	fmt.Fprintf(w, "%s load test: %s (started %s, ran %s)\n\n", r.Tool, verdict, r.Started.Format(time.RFC3339), r.Duration)
	if results != "" {
		fmt.Fprintln(w, strings.TrimRight(results, "\n"))
		fmt.Fprintln(w)
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "RESULT\tCHECK\tOBSERVED\tTARGET\tSOURCE")
	for _, c := range r.Checks {
		res := "pass"
		switch {
		case c.Skipped:
			res = "skip"
		case !c.Pass:
			res = "FAIL"
		}
		obs, tgt := "-", "-"
		if !c.Skipped {
			obs = fmt.Sprintf("%.4g%s", c.Observed, c.Unit)
			tgt = fmt.Sprintf("%s %.4g%s", c.Op, c.Threshold, c.Unit)
		} else {
			tgt = c.Note
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", res, c.Name, obs, tgt, c.Source)
	}
	_ = tw.Flush()
	for _, n := range r.Notes {
		fmt.Fprintf(w, "note: %s\n", n)
	}
}

// Save writes report.json and summary.txt into dir (created if missing) and the summary to
// stdout.
func (r *Report) Save(dir, results string) error {
	var sb strings.Builder
	r.WriteText(&sb, results)
	fmt.Print(sb.String())
	if dir == "" {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "report.json"), append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "summary.txt"), []byte(sb.String()), 0o644)
}
