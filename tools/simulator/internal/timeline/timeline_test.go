package timeline

import (
	"strings"
	"testing"

	"github.com/squelch/squelch/packages/edgekit/proto"
	"github.com/squelch/squelch/tools/simulator/internal/render"
	"github.com/squelch/squelch/tools/simulator/internal/scenario"
)

func ip(v int) *int         { return &v }
func fp(v float64) *float64 { return &v }
func clip(frames int) render.Audio {
	a := render.Audio{}
	for i := 0; i < frames; i++ {
		a.Packets = append(a.Packets, []byte{byte(i)})
	}
	return a
}

func base() *scenario.Scenario {
	return &scenario.Scenario{
		Name: "t", DurationS: 30, Receiver: "ksfo-sim-01",
		Feeds: []scenario.Feed{{ID: "0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b", Label: "SFO Tower", FrequencyKHz: 120500}},
		Aircraft: []scenario.Aircraft{{Icao24: "a4c2f1", Callsign: "UAL574", Track: []scenario.Waypoint{
			{T: 0, Lat: 37.5, Lon: -122.2, AltFt: ip(3000), GsKt: fp(160)},
			{T: 20, Lat: 37.6, Lon: -122.35, AltFt: ip(1000), GsKt: fp(140), Squawk: "7700"},
		}}},
		Transmissions: []scenario.Transmission{
			{At: 1, Feed: "SFO Tower", Speaker: "atc", Callsign: "UAL574", Text: "a"},
			{At: 1.5, Feed: "SFO Tower", Speaker: "pilot", Callsign: "UAL574", Text: "b"}, // overlaps: must be shifted
		},
	}
}

func TestOverlapIsShiftedAndWellFormed(t *testing.T) {
	s := base()
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	tl, err := Build(s, []render.Audio{clip(100), clip(50)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tl.Warnings) != 1 || !strings.Contains(tl.Warnings[0], "moved") {
		t.Fatalf("warnings %v", tl.Warnings)
	}
	if tl.Truth[1].StartMs != 1000+2000+minGapMs {
		t.Fatalf("second call starts at %d", tl.Truth[1].StartMs)
	}
	openNow, audio := false, 0
	for _, e := range tl.Events {
		switch e.Kind {
		case Open:
			if openNow {
				t.Fatal("open while open")
			}
			openNow = true
		case Close:
			if !openNow {
				t.Fatal("close while closed")
			}
			openNow = false
		case Audio:
			if !openNow {
				t.Fatal("audio outside carrier")
			}
			audio++
		}
	}
	if audio != 150 || tl.Truth[0].Icao24 != "a4c2f1" {
		t.Fatalf("audio=%d truth=%+v", audio, tl.Truth[0])
	}
}

func TestADSBInterpolation(t *testing.T) {
	m := interpolate(base().Aircraft[0], 10)
	if *m.AltFt != 2000 || m.Lat != 37.55 || *m.VrateFpm != -6000 || m.Squawk != nil {
		t.Fatalf("mid-point %+v alt=%d vr=%d", m, *m.AltFt, *m.VrateFpm)
	}
	if tr := *m.TrackDeg; tr < 290 || tr > 320 {
		t.Fatalf("track %v, want north-west", tr)
	}
	end := interpolate(base().Aircraft[0], 20)
	if end.Squawk == nil || *end.Squawk != "7700" {
		t.Fatal("squawk from final waypoint missing")
	}
}

func TestStuckCarrierForcedResquelch(t *testing.T) {
	s := base()
	s.DurationS = 120
	s.Transmissions = nil
	s.Faults = []scenario.Fault{{At: 10, Kind: scenario.FaultStuckCarrier, DurationS: 90, Feed: "SFO Tower"}}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	tl, err := Build(s, nil, map[int]render.Audio{0: clip(50)})
	if err != nil {
		t.Fatal(err)
	}
	var closeAt int64 = -1
	frames := 0
	sawStuck, sawFullDuty := false, false
	for _, e := range tl.Events {
		switch e.Kind {
		case Audio:
			frames++
		case Close:
			if e.Reason != proto.CloseForcedResquelch {
				t.Fatalf("close reason %q", e.Reason)
			}
			closeAt = e.T
		case Health:
			hf := e.Health.Feeds[0]
			if hf.SquelchDuty == 1 {
				sawFullDuty = true
			}
			if hf.StuckSquelch {
				sawStuck = true
				if e.T < 70000 {
					t.Fatal("stuck reported before the forced re-squelch")
				}
			}
		}
	}
	if closeAt != 70000 || frames != 3000 || !sawStuck || !sawFullDuty {
		t.Fatalf("closeAt=%d frames=%d stuck=%v duty=%v", closeAt, frames, sawStuck, sawFullDuty)
	}
}

func TestTransmissionPastEndFails(t *testing.T) {
	s := base()
	s.DurationS = 3
	if _, err := Build(s, []render.Audio{clip(100), clip(50)}, nil); err == nil {
		t.Fatal("expected error for a call running past the end")
	}
}

func TestCallsBeforeStuckCarrierKeepTheirSlot(t *testing.T) {
	s := base()
	s.DurationS = 120
	s.Transmissions = []scenario.Transmission{
		{At: 1, Feed: "SFO Tower", Speaker: "atc", Callsign: "UAL574", Text: "early"},
		{At: 72, Feed: "SFO Tower", Speaker: "atc", Callsign: "UAL574", Text: "late"},
	}
	s.Faults = []scenario.Fault{{At: 10, Kind: scenario.FaultStuckCarrier, DurationS: 90, Feed: "SFO Tower"}}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	tl, err := Build(s, []render.Audio{clip(100), clip(100)}, map[int]render.Audio{0: clip(50)})
	if err != nil {
		t.Fatal(err)
	}
	if tl.Truth[0].StartMs != 1000 || tl.Truth[1].StartMs != 72000 || len(tl.Warnings) != 0 {
		t.Fatalf("starts %d %d warnings %v", tl.Truth[0].StartMs, tl.Truth[1].StartMs, tl.Warnings)
	}
}
