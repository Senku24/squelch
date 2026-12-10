package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const good = `
site: ksfo-sim-01
ingest_url: wss://localhost:7443/v1/edge
tls: { dev_pki: true }
data_dir: /tmp/edge
feeds:
  - id: 0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b
    label: SFO Tower
    frequency_khz: 120500
    input: { kind: rtl_fm, device: "0", gain_db: 40 }
    squelch: { open_above_noise_db: 10 }
  - id: 30000000-0000-7000-8000-000000000002
    frequency_khz: 121800
    input: { kind: tcp, addr: "127.0.0.1:7601" }
adsb: { url: "http://127.0.0.1:8080/data/aircraft.json" }
`

func TestParseAppliesDefaults(t *testing.T) {
	c, err := Parse([]byte(good))
	if err != nil {
		t.Fatal(err)
	}
	if c.ReceiverID != "20000000-0000-7000-8000-000000000001" {
		t.Fatalf("receiver id from dev pki: %q", c.ReceiverID)
	}
	if c.Encoding != "cbor" || c.RetentionH != 72 || c.Reconnect.MaxMs != 60000 || c.ADSB.PollMs != 1000 {
		t.Fatalf("defaults: %+v", c)
	}
	s := c.FeedSquelch(0)
	if s.OpenAboveNoiseDB != 10 || s.CloseAboveNoiseDB != 5 || s.HangMs != 300 || s.StuckAfterS != 60 {
		t.Fatalf("feed squelch override: %+v", s)
	}
	if c.FeedSquelch(1).OpenAboveNoiseDB != 8 {
		t.Fatal("global squelch default")
	}
	if !strings.Contains(c.EdgeURL(), "enc=cbor") {
		t.Fatal(c.EdgeURL())
	}
	if _, err := c.ClientTLS(); err != nil {
		t.Fatal(err)
	}
}

func TestValidationErrors(t *testing.T) {
	cases := map[string]string{
		"dev pki for a remote host": strings.Replace(good, "wss://localhost:7443", "wss://ingest.squelch.example", 1),
		"plain ws":                  strings.Replace(good, "wss://", "ws://", 1),
		"frequency outside airband": strings.Replace(good, "frequency_khz: 121800", "frequency_khz: 162550", 1),
		"inverted hysteresis":       strings.Replace(good, "open_above_noise_db: 10", "open_above_noise_db: 4", 1),
		"unknown key":               good + "\nbogus: 1\n",
		"missing tcp addr":          strings.Replace(good, `addr: "127.0.0.1:7601"`, `addr: ""`, 1),
		"duplicate feed":            strings.Replace(good, "30000000-0000-7000-8000-000000000002", "0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b", 1),
		"no certificate":            strings.Replace(good, "tls: { dev_pki: true }", "receiver_id: 20000000-0000-7000-8000-000000000001", 1),
	}
	for name, y := range cases {
		if _, err := Parse([]byte(y)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestExampleConfigParses(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "deploy", "edge.example.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	// The example uses production certificate paths that do not exist here; parsing and
	// validation must still succeed.
	if _, err := Parse(b); err != nil {
		t.Fatal(err)
	}
}
