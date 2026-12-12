package report

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFinalizeAndSave(t *testing.T) {
	r := &Report{Tool: "cdn", Started: time.Unix(0, 0).UTC(), Duration: "1s"}
	r.Checks = []Check{
		AtMost("error_rate", 0.0005, 0.001, "", "BACKEND §7"),
		AtLeast("connect_success", 0.95, 0.999, "", "x"),
		Skip("origin_growth", "no --origin-metrics"),
	}
	r.Finalize()
	if r.Pass {
		t.Fatal("report with a failing check must fail")
	}
	if !r.Checks[0].Pass || r.Checks[1].Pass || !r.Checks[2].Pass {
		t.Fatalf("checks: %+v", r.Checks)
	}
	dir := t.TempDir()
	if err := r.Save(dir, "results here"); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	var back Report
	if err := json.Unmarshal(b, &back); err != nil || back.Pass {
		t.Fatalf("round trip: %v %+v", err, back)
	}
	txt, _ := os.ReadFile(filepath.Join(dir, "summary.txt"))
	for _, want := range []string{"FAIL", "connect_success", "skip", "results here"} {
		if !strings.Contains(string(txt), want) {
			t.Fatalf("summary missing %q:\n%s", want, txt)
		}
	}
}
