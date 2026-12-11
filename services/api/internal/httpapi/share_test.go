package httpapi

import (
	"testing"
	"time"

	contracts "github.com/squelch/squelch/packages/contracts/go"
	"github.com/squelch/squelch/services/api/internal/store"
)

func TestShareLinesLabels(t *testing.T) {
	t0 := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	end := t0.Add(3 * time.Second)
	cs := "UAL574"
	lines := []store.ShareLine{
		{Start: t0, End: &end, Role: "atc", Text: "United 574 cleared to land"},
		{Start: t0.Add(4 * time.Second), Role: "pilot", Text: "cleared to land United 574", Callsign: &cs},
		{Start: t0.Add(9 * time.Second), Role: "pilot", Text: "unsure or blocked speaker"},
		{Start: t0.Add(-time.Second), Role: "weird", Text: "x"},
	}
	got := shareLines(lines, t0, "SFO Tower")
	if len(got) != 4 {
		t.Fatalf("len = %d", len(got))
	}
	if got[0].SpeakerLabel == nil || *got[0].SpeakerLabel != "SFO Tower" || got[0].DurationMs == nil || *got[0].DurationMs != 3000 {
		t.Fatalf("atc line = %+v", got[0])
	}
	if got[1].SpeakerLabel == nil || *got[1].SpeakerLabel != "UAL574" || got[1].OffsetMs != 4000 {
		t.Fatalf("pilot line = %+v", got[1])
	}
	if got[2].SpeakerLabel != nil {
		t.Fatalf("unsure pilot must have no label: %+v", got[2])
	}
	if got[3].SpeakerRole != contracts.ShareTransmissionSpeakerRoleUnknown || got[3].OffsetMs != 0 {
		t.Fatalf("unknown line = %+v", got[3])
	}
}

func TestShareFeedFrequency(t *testing.T) {
	icao, name := "KSFO", "San Francisco Intl"
	f, a := shareFeed(store.ShareFeedRow{Label: "SFO Tower", Kind: "tower", FrequencyKHz: 120500, AirportICAO: &icao, AirportName: &name})
	if f == nil || *f.FrequencyMhz != "120.500" || a == nil || a.Icao != "KSFO" {
		t.Fatalf("feed=%+v airport=%+v", f, a)
	}
}
