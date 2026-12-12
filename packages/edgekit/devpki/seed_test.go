package devpki

import (
	"os"
	"strings"
	"testing"
)

// TestSeedFingerprints keeps db/seed/dev.sql in step with the deterministic dev certificates.
func TestSeedFingerprints(t *testing.T) {
	b, err := os.ReadFile("../../../db/seed/dev.sql")
	if err != nil {
		t.Skip("seed not found:", err)
	}
	seed := string(b)
	for site := range Receivers {
		if want := "'" + site + "', '" + Receiver(site).Fingerprint() + "'"; !strings.Contains(seed, want) {
			t.Errorf("db/seed/dev.sql: %s fingerprint is stale; want %s", site, Receiver(site).Fingerprint())
		}
	}
}
