package check

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestObservabilityConfig validates the committed config (run from this directory).
func TestObservabilityConfig(t *testing.T) {
	root, _ := filepath.Abs("..")
	repo, _ := filepath.Abs("../../..")
	r := Validate(root, repo)
	if len(r.Problems) > 0 {
		t.Fatalf("%d problems:\n  %s", len(r.Problems), strings.Join(r.Problems, "\n  "))
	}
}

// The chaos suite asserts these alerts by name; renaming one must break this test.
func TestChaosAlertsExist(t *testing.T) {
	root, _ := filepath.Abs("..")
	names, err := Alerts(root)
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, n := range names {
		have[n] = true
	}
	for _, want := range []string{"FeedOffline", "ASRBacklog", "ASRWorkersDown", "RedpandaDown", "AudioStalled", "AdsbLolBreakerOpen", "IngestBusBacklog"} {
		if !have[want] {
			t.Errorf("alert %s missing (tools/chaos depends on it)", want)
		}
	}
}

func TestBalanced(t *testing.T) {
	for _, ok := range []string{`sum(rate(x{a="(b"}[5m]))`, `a`, `(b[1m])`} {
		if err := Balanced(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{`sum(rate(x[5m])`, `a)`, `x{a="b}`, `(]`} {
		if Balanced(bad) == nil {
			t.Errorf("%q should fail", bad)
		}
	}
}

func TestValidateCatchesProblems(t *testing.T) {
	dir := t.TempDir()
	must := func(p, s string) {
		_ = os.MkdirAll(filepath.Dir(filepath.Join(dir, p)), 0o755)
		if err := os.WriteFile(filepath.Join(dir, p), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	must("prometheus/rules/a.yml", `groups:
  - name: g
    rules:
      - alert: X
        expr: squelch:undefined > 1
        labels: { severity: critical }
        annotations: { summary: s, runbook_url: docs/runbooks/missing.md }
`)
	must("grafana/dashboards/d.json", `{"uid":"u","panels":[{"type":"timeseries","title":"p","targets":[{"expr":"sum(x"}]}]}`)
	r := Validate(dir, dir)
	joined := strings.Join(r.Problems, "\n")
	for _, want := range []string{"severity", "runbook", "squelch:undefined", "unclosed"} {
		if !strings.Contains(joined, want) {
			t.Errorf("expected a problem mentioning %q, got:\n%s", want, joined)
		}
	}
}
