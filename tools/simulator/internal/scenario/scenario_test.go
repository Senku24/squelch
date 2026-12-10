package scenario

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const good = `name: %s
duration_s: 60
receiver: ksfo-sim-01
feeds:
  - { id: 0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b, label: SFO Tower, frequency_khz: 120500 }
transmissions:
  - { at: 1, feed: SFO Tower, speaker: pilot, callsign: UAL574, text: "hello" }
aircraft:
  - icao24: a4c2f1
    callsign: UAL574
    track: [ { t: 0, lat: 37.6, lon: -122.3 } ]
`

func write(t *testing.T, name, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name+".yaml")
	if err := os.WriteFile(p, []byte(strings.Replace(body, "%s", name, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadGood(t *testing.T) {
	s, err := Load(write(t, "ok", good))
	if err != nil {
		t.Fatal(err)
	}
	if s.ReceiverID() != "20000000-0000-7000-8000-000000000001" {
		t.Fatalf("receiver id %q", s.ReceiverID())
	}
}

func TestRejects(t *testing.T) {
	cases := map[string]func(string) string{
		"name mismatch":      func(b string) string { return strings.Replace(b, "name: %s", "name: other", 1) },
		"unknown field":      func(b string) string { return b + "bogus: 1\n" },
		"uk receiver":        func(b string) string { return strings.Replace(b, "ksfo-sim-01", "egll-sim-01", 1) },
		"bad feed uuid":      func(b string) string { return strings.Replace(b, "0193b0f2-7c1e", "XYZ", 1) },
		"off-band frequency": func(b string) string { return strings.Replace(b, "120500", "88500", 1) },
		"pilot no callsign":  func(b string) string { return strings.Replace(b, "callsign: UAL574, text", "text", 1) },
		"unknown aircraft":   func(b string) string { return strings.Replace(b, "callsign: UAL574, text", "callsign: DAL1, text", 1) },
		"upper icao":         func(b string) string { return strings.Replace(b, "a4c2f1", "A4C2F1", 1) },
		"tx after end":       func(b string) string { return strings.Replace(b, "at: 1,", "at: 61,", 1) },
		"stuck over call": func(b string) string {
			return b + "faults:\n  - { at: 0.8, kind: stuck_carrier, feed: SFO Tower, duration_s: 30 }\n"
		},
		"unknown fault": func(b string) string { return b + "faults:\n  - { at: 1, kind: meteor, duration_s: 1 }\n" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(write(t, "s", mutate(good))); err == nil {
				t.Fatal("expected a validation error")
			}
		})
	}
}
