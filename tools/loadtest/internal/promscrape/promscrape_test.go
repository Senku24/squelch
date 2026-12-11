package promscrape

import (
	"strings"
	"testing"
)

const sample = `# HELP relay_requests_total Origin requests by kind and status code.
# TYPE relay_requests_total counter
relay_requests_total{kind="playlist",code="200"} 120
relay_requests_total{kind="part",code="200"} 4000
relay_requests_total{kind="part",code="404"} 3
ws_messages_dropped_total{type="caption"} 17
ws_messages_dropped_total{type="positions"} 2
process_resident_memory_bytes 1.048576e+08
weird{label="a \"quoted\" value",x="y"} 1 1700000000000
broken line here
`

func TestParseAndSum(t *testing.T) {
	s, err := Parse(strings.NewReader(sample))
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Sum("relay_requests_total", nil); got != 4123 {
		t.Fatalf("sum = %v", got)
	}
	if got := s.Sum("relay_requests_total", map[string]string{"kind": "part", "code": "200"}); got != 4000 {
		t.Fatalf("part 200 = %v", got)
	}
	by := s.SumBy("ws_messages_dropped_total", "type")
	if by["caption"] != 17 || by["positions"] != 2 {
		t.Fatalf("by = %v", by)
	}
	if got := s.Sum("process_resident_memory_bytes", nil); got != 104857600 {
		t.Fatalf("rss = %v", got)
	}
	if got := s.Sum("weird", map[string]string{"label": `a "quoted" value`}); got != 1 {
		t.Fatalf("escaped label = %v", got)
	}
}
