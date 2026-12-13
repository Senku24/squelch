package follow

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"

	contracts "github.com/squelch/squelch/packages/contracts/go"
	"github.com/squelch/squelch/services/api/internal/store"
)

const (
	sfoAirport = "10000000-0000-7000-8000-000000000001"
	nct        = "10000000-0000-7000-8000-000000000002"
	zoa        = "10000000-0000-7000-8000-000000000003"
	sfoTower   = "0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b"
	sfoGround  = "30000000-0000-7000-8000-000000000002"
	nctApp     = "30000000-0000-7000-8000-000000000003"
	zoaFeed    = "30000000-0000-7000-8000-000000000005"
)

func sp(s string) *string   { return &s }
func fp(f float64) *float64 { return &f }
func ip(i int) *int         { return &i }

func testIndex(t *testing.T) *Index {
	t.Helper()
	lat, lon, elev := 37.6213, -122.3790, 13
	facs := []store.FacilityRow{
		{ID: sfoAirport, Kind: "airport", Ident: "KSFO", Name: "San Francisco Intl", Market: "US", AirportICAO: sp("KSFO"),
			AirportLat: &lat, AirportLon: &lon, ElevationFt: &elev,
			Geometry: json.RawMessage(`{"type":"Point","coordinates":[-122.3790,37.6213],"radius_nm":5,
				"surface":[[-122.395,37.605],[-122.355,37.605],[-122.355,37.635],[-122.395,37.635],[-122.395,37.605]],
				"frequencies":[{"kind":"tower","label":"SFO Tower","frequency_khz":120500},{"kind":"ground","label":"SFO Ground","frequency_khz":121800}]}`)},
		{ID: nct, Kind: "tracon", Ident: "NCT", Name: "NorCal Approach", Market: "US", AirportICAO: sp("KSFO"),
			Geometry: json.RawMessage(`{"type":"FeatureCollection","features":[
				{"type":"Feature","properties":{"name":"NorCal SFO Final","min_alt_ft":0,"max_alt_ft":18000,"frequency_khz":135650,"feed_kind":"approach"},
				 "geometry":{"type":"Polygon","coordinates":[[[-122.9,37.2],[-121.7,37.2],[-121.7,38.1],[-122.9,38.1],[-122.9,37.2]]]}}]}`)},
		{ID: zoa, Kind: "artcc", Ident: "ZOA", Name: "Oakland Center", Market: "US",
			Geometry: json.RawMessage(`{"type":"FeatureCollection","features":[
				{"type":"Feature","properties":{"name":"Oakland Center sector 33","min_alt_ft":0,"max_alt_ft":60000,"frequency_khz":132800},
				 "geometry":{"type":"Polygon","coordinates":[[[-125,35],[-119,35],[-119,38.5],[-125,38.5],[-125,35]]]}},
				{"type":"Feature","properties":{"name":"Oakland Center sector 14","min_alt_ft":0,"max_alt_ft":60000,"frequency_khz":133500},
				 "geometry":{"type":"Polygon","coordinates":[[[-125,38.5],[-119,38.5],[-119,42],[-125,42],[-125,38.5]]]}}]}`)},
	}
	feeds := []store.FollowFeedRow{
		{ID: sfoTower, FacilityID: sfoAirport, Kind: "tower", Label: "SFO Tower", FrequencyKHz: 120500},
		{ID: sfoGround, FacilityID: sfoAirport, Kind: "ground", Label: "SFO Ground", FrequencyKHz: 121800},
		{ID: nctApp, FacilityID: nct, Kind: "approach", Label: "NorCal Approach", FrequencyKHz: 135650},
		{ID: zoaFeed, FacilityID: zoa, Kind: "center", Label: "Oakland Center", FrequencyKHz: 132800},
	}
	idx, errs := BuildIndex(facs, feeds)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	return idx
}

func pos(icao string, ts time.Time, lat, lon float64, alt int, phase string, onGround bool, gs, track float64) contracts.TopicPositionFused {
	return contracts.TopicPositionFused{SchemaVersion: 1, Icao24: icao, Ts: ts, Lat: lat, Lon: lon, AltFt: ip(alt), Phase: phase,
		OnGround: onGround, GsKt: fp(gs), TrackDeg: fp(track), Callsign: sp("UAL574")}
}

func TestControlling(t *testing.T) {
	idx := testIndex(t)
	cases := []struct {
		name string
		p    Position
		want string
	}{
		{"on approach far out", Position{Lat: 37.5476, Lon: -122.2025, AltFt: 2700, HasAlt: true, Phase: "approach"}, "feed:" + nctApp},
		{"short final", Position{Lat: 37.6117, Lon: -122.3573, AltFt: 400, HasAlt: true, Phase: "landing"}, "feed:" + sfoTower},
		{"taxiing", Position{Lat: 37.6194, Lon: -122.3759, OnGround: true, Phase: "ground"}, "feed:" + sfoGround},
		{"high over the valley", Position{Lat: 36.5, Lon: -120.5, AltFt: 35000, HasAlt: true, Phase: "cruise"}, "feed:" + zoaFeed},
		{"north, uncarried sector", Position{Lat: 40.0, Lon: -122.0, AltFt: 35000, HasAlt: true, Phase: "cruise"}, "gap:" + zoa + ":Oakland Center sector 14"},
		{"outside data", Position{Lat: 10, Lon: 10, AltFt: 35000, HasAlt: true}, "none"},
	}
	for _, c := range cases {
		if got := idx.Controlling(c.p).Key(); got != c.want {
			t.Errorf("%s: %s want %s", c.name, got, c.want)
		}
	}
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func newTestEngine(t *testing.T, c *clock) (*Engine, *[]contracts.FollowState) {
	var got []contracts.FollowState
	e := NewEngine(Config{Now: c.now}, nil, nil, &MemoryStates{}, func(_ context.Context, s contracts.FollowState) error {
		got = append(got, s)
		return nil
	}, nil, nil)
	e.SetIndex(testIndex(t))
	return e, &got
}

func step(e *Engine, now time.Time, got *[]contracts.FollowState) {
	for _, s := range e.Step(now) {
		e.publish(context.Background(), s)
	}
}

// handoff_approach_to_tower: Approach -> Tower within 2 s of the end of the handoff
// instruction, never while a transmission on Approach is in progress.
func TestHandoffApproachToTower(t *testing.T) {
	t0 := time.Date(2026, 12, 11, 16, 0, 0, 0, time.UTC)
	c := &clock{t0}
	e, got := newTestEngine(t, c)
	e.Track("a4c2f1")
	e.Position(pos("a4c2f1", t0, 37.5476, -122.2025, 2700, "approach", false, 165, 290))
	step(e, t0, got)
	if len(*got) != 1 || (*got)[0].FeedId.String() != nctApp || (*got)[0].State != StateTuned {
		t.Fatalf("initial: %+v", *got)
	}
	instrEnd := t0.Add(5 * time.Second)
	e.TxClosed(contracts.TopicTransmissionClosed{SchemaVersion: 1, TransmissionID: "tx1", FeedID: nctApp, StartTs: t0, EndTs: instrEnd, Source: "live"})
	c.t = instrEnd.Add(1200 * time.Millisecond) // transcript arrives 1.2 s after the instruction ends
	e.Transcript(contracts.TopicTranscript{SchemaVersion: 1, TransmissionID: "tx1", FeedID: nctApp, SpeakerRole: "atc",
		Text: "United five seventy four, contact San Francisco tower one two zero point five, good day.", Callsigns: []string{"UAL574"}})
	for c.t.Before(instrEnd.Add(2 * time.Second)) {
		step(e, c.t, got)
		if len(*got) != 1 {
			t.Fatalf("switched early at %v", c.t.Sub(instrEnd))
		}
		c.t = c.t.Add(100 * time.Millisecond)
	}
	step(e, c.t, got)
	if len(*got) != 2 {
		t.Fatalf("no switch by %v", c.t.Sub(instrEnd))
	}
	s := (*got)[1]
	if s.FeedId.String() != sfoTower || *s.Reason != ReasonHandoff || *s.FromLabel != "NorCal Approach" || *s.ToLabel != "SFO Tower" {
		t.Fatalf("switch: %+v", s)
	}
	if lag := c.t.Sub(instrEnd); lag > 2*time.Second+100*time.Millisecond {
		t.Fatalf("switch %v after the instruction", lag)
	}
	// Predictions keep saying Approach (still 9 nm out): the heard handoff holds.
	for i := 1; i <= 5; i++ {
		c.t = c.t.Add(time.Second)
		e.Position(pos("a4c2f1", c.t, 37.55, -122.21, 2600, "approach", false, 160, 290))
		step(e, c.t, got)
	}
	if len(*got) != 2 {
		t.Fatalf("prediction undid the handoff: %+v", (*got)[2:])
	}
}

func TestHandoffWaitsForTransmission(t *testing.T) {
	t0 := time.Date(2026, 12, 11, 16, 0, 0, 0, time.UTC)
	c := &clock{t0}
	e, got := newTestEngine(t, c)
	e.Track("a4c2f1")
	e.Position(pos("a4c2f1", t0, 37.5476, -122.2025, 2700, "approach", false, 165, 290))
	step(e, t0, got)
	e.TxClosed(contracts.TopicTransmissionClosed{SchemaVersion: 1, TransmissionID: "tx1", FeedID: nctApp, StartTs: t0, EndTs: t0.Add(4 * time.Second), Source: "live"})
	c.t = t0.Add(5 * time.Second)
	e.Transcript(contracts.TopicTranscript{TransmissionID: "tx1", FeedID: nctApp, SpeakerRole: "atc", Text: "UAL574 contact tower 120.5", Callsigns: []string{"UAL574"}})
	// Another transmission on Approach ends at +7 s: the switch waits until +9 s.
	e.TxClosed(contracts.TopicTransmissionClosed{SchemaVersion: 1, TransmissionID: "tx2", FeedID: nctApp, StartTs: t0.Add(5 * time.Second), EndTs: t0.Add(7 * time.Second), Source: "live"})
	c.t = t0.Add(8 * time.Second)
	step(e, c.t, got)
	if len(*got) != 1 {
		t.Fatal("switched during the grace after a transmission")
	}
	c.t = t0.Add(9 * time.Second)
	step(e, c.t, got)
	if len(*got) != 2 || (*got)[1].FeedId.String() != sfoTower {
		t.Fatalf("%+v", *got)
	}
}

func TestPredictedNeedsHysteresis(t *testing.T) {
	t0 := time.Date(2026, 12, 11, 16, 0, 0, 0, time.UTC)
	c := &clock{t0}
	e, got := newTestEngine(t, c)
	e.Track("a4c2f1")
	e.Position(pos("a4c2f1", t0, 37.5476, -122.2025, 2700, "approach", false, 150, 290))
	step(e, t0, got)
	for i := 1; i <= 3; i++ {
		c.t = t0.Add(time.Duration(i) * time.Second)
		e.Position(pos("a4c2f1", c.t, 37.6117, -122.3573, 400, "landing", false, 140, 290))
		step(e, c.t, got)
		if i < 3 && len(*got) != 1 {
			t.Fatalf("switched after %d updates", i)
		}
	}
	if len(*got) != 2 || (*got)[1].FeedId.String() != sfoTower || *(*got)[1].Reason != ReasonPredicted {
		t.Fatalf("%+v", *got)
	}
}

func TestGapWithNextFacility(t *testing.T) {
	t0 := time.Date(2026, 12, 11, 16, 0, 0, 0, time.UTC)
	c := &clock{t0}
	e, got := newTestEngine(t, c)
	e.Track("a4c2f1")
	// Southbound at 450 kt in the uncarried sector, 60 nm north of the carried one.
	e.Position(pos("a4c2f1", t0, 39.5, -122.0, 35000, "cruise", false, 450, 180))
	step(e, t0, got)
	if len(*got) != 1 {
		t.Fatalf("%+v", *got)
	}
	s := (*got)[0]
	if s.State != StateGap || s.FeedId != nil || s.NextFeedId == nil || s.NextFeedId.String() != zoaFeed || s.EtaSeconds == nil {
		t.Fatalf("gap: %+v", s)
	}
	if *s.EtaSeconds < 420 || *s.EtaSeconds > 540 { // 60 nm at 450 kt = 8 min
		t.Fatalf("eta %d", *s.EtaSeconds)
	}
}

func TestLostAndLanded(t *testing.T) {
	t0 := time.Date(2026, 12, 11, 16, 0, 0, 0, time.UTC)
	c := &clock{t0}
	e, got := newTestEngine(t, c)
	e.Track("a4c2f1")
	e.Position(pos("a4c2f1", t0, 37.6117, -122.3573, 400, "landing", false, 140, 290))
	step(e, t0, got)
	c.t = t0.Add(time.Second)
	e.Position(pos("a4c2f1", c.t, 37.6194, -122.3759, 13, "ground", true, 30, 290))
	step(e, c.t, got)
	if (*got)[len(*got)-1].State != StateLanded {
		t.Fatalf("%+v", (*got)[len(*got)-1])
	}
	c.t = t0.Add(2 * time.Minute)
	step(e, c.t, got)
	if (*got)[len(*got)-1].State != StateLost {
		t.Fatalf("%+v", (*got)[len(*got)-1])
	}
}

func TestBlockedNeverTracked(t *testing.T) {
	e := NewEngine(Config{}, nil, nil, nil, nil, func(i string) bool { return i == "a81c3e" }, nil)
	e.Position(pos("a81c3e", time.Now(), 37.6, -122.3, 1000, "approach", false, 100, 0))
	if e.Seen("a81c3e") || e.Predict("a81c3e") != nil {
		t.Fatal("blocked aircraft kept")
	}
}

// GET /aircraft/{icao24}/follow on an aircraft without stored state predicts from the latest
// position. Predictions are not state changes: they must not count in follow_state_changes_total
// (an earlier version subtracted from the counter, which panics).
func TestPredictDoesNotCountStateChange(t *testing.T) {
	t0 := time.Date(2026, 12, 11, 16, 0, 0, 0, time.UTC)
	c := &clock{t0}
	e, _ := newTestEngine(t, c)
	e.Position(pos("a4c2f1", t0, 37.5476, -122.2025, 2700, "approach", false, 150, 290))
	before := testutil.ToFloat64(mStates.WithLabelValues(StateTuned))
	s := e.Predict("a4c2f1")
	if s == nil || s.State != StateTuned || s.Reason == nil || *s.Reason != ReasonPredicted || s.FeedId.String() != nctApp {
		t.Fatalf("prediction %+v", s)
	}
	if after := testutil.ToFloat64(mStates.WithLabelValues(StateTuned)); after != before {
		t.Fatalf("follow_state_changes_total{state=tuned} moved %v -> %v on a prediction", before, after)
	}
}
