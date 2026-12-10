package track

import (
	"math"
	"math/rand/v2"
	"testing"
	"time"
)

var (
	t0   = time.Date(2026, 12, 11, 16, 0, 0, 0, time.UTC)
	ksfo = Airport{ICAO: "KSFO", Lat: 37.6213, Lon: -122.3790, ElevationFt: 13}
)

func p[T any](v T) *T { return &v }

// line returns the true position after s seconds flying from (lat,lon) at gs knots on track.
func line(lat, lon, gs, track, s float64) (float64, float64) {
	d := gs * ktToMS * s
	rad := track * math.Pi / 180
	n, e := d*math.Cos(rad), d*math.Sin(rad)
	return lat + n/earthRadiusM*180/math.Pi, lon + e/(earthRadiusM*math.Cos(lat*math.Pi/180))*180/math.Pi
}

func distM(lat1, lon1, lat2, lon2 float64) float64 { return haversineNM(lat1, lon1, lat2, lon2) * 1852 }

func TestKalmanSmoothsNoise(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	tr := New(nil)
	const gs, trk = 140.0, 284.0
	var rawErr, fusedErr float64
	var n int
	for s := range 180 {
		lat, lon := line(37.55, -122.25, gs, trk, float64(s))
		// 40 m position noise (worse than NACp 8), exact velocity report.
		nLat, nLon := line(lat, lon, 40/ktToMS*rng.NormFloat64()/1, rng.Float64()*360, 1)
		tr.Ingest(Obs{Icao24: "a4c2f1", Ts: t0.Add(time.Duration(s) * time.Second), Lat: nLat, Lon: nLon,
			AltFt: p(2000), GsKt: p(gs), TrackDeg: p(trk), Source: SourceOwn})
		out := tr.Emit()
		if len(out) != 1 {
			t.Fatalf("second %d: emitted %d", s, len(out))
		}
		if s < 20 {
			continue // filter warm-up
		}
		rawErr += math.Pow(distM(lat, lon, nLat, nLon), 2)
		fusedErr += math.Pow(distM(lat, lon, out[0].Lat, out[0].Lon), 2)
		n++
		if d := math.Abs(*out[0].GsKt - gs); d > 3 {
			t.Fatalf("second %d: gs %.1f", s, *out[0].GsKt)
		}
		if d := math.Abs(*out[0].TrackDeg - trk); d > 2 {
			t.Fatalf("second %d: track %.1f", s, *out[0].TrackDeg)
		}
	}
	raw, fused := math.Sqrt(rawErr/float64(n)), math.Sqrt(fusedErr/float64(n))
	t.Logf("rms error raw %.1f m, fused %.1f m", raw, fused)
	if fused > raw*0.6 {
		t.Fatalf("smoothing too weak: raw %.1f m, fused %.1f m", raw, fused)
	}
}

func TestOneHertzGridAndDedupe(t *testing.T) {
	tr := New(nil)
	fix := func(ms int, src string) Result {
		lat, lon := line(37.6, -122.3, 150, 90, float64(ms)/1000)
		return tr.Ingest(Obs{Icao24: "a9e3b2", Ts: t0.Add(time.Duration(ms) * time.Millisecond), Lat: lat, Lon: lon,
			GsKt: p(150.0), TrackDeg: p(90.0), AltFt: p(3000), Source: src})
	}
	if r := fix(200, SourceOwn); r != Started {
		t.Fatalf("first fix: %s", r)
	}
	if r := fix(220, SourceOwn); r != Duplicate {
		t.Fatalf("second receiver 20 ms later: %s", r)
	}
	if r := fix(700, SourceOwn); r != Accepted {
		t.Fatalf("0.7 s: %s", r)
	}
	out := tr.Emit()
	if len(out) != 1 || !out[0].Ts.Equal(t0) {
		t.Fatalf("emit: %+v", out)
	}
	// The fused point is the state at the whole second, ~0.7 s before the last fix.
	wantLat, wantLon := line(37.6, -122.3, 150, 90, 0)
	if d := distM(out[0].Lat, out[0].Lon, wantLat, wantLon); d > 25 {
		t.Fatalf("grid point %.1f m off", d)
	}
	if r := fix(900, SourceOwn); r != Accepted {
		t.Fatal(r)
	}
	if out := tr.Emit(); len(out) != 0 {
		t.Fatalf("same second emitted twice: %+v", out)
	}
	if r := fix(500, SourceOwn); r != OutOfOrder {
		t.Fatalf("late fix: %s", r)
	}
	if r := fix(2500, SourceADSBLol); r != Superseded {
		t.Fatalf("adsb.lol while own covers: %s", r)
	}
	if r := fix(1300, SourceOwn); r != Accepted {
		t.Fatal(r)
	}
	if out := tr.Emit(); len(out) != 1 || !out[0].Ts.Equal(t0.Add(time.Second)) || out[0].Source != SourceOwn {
		t.Fatalf("second 1: %+v", out)
	}
	// Own coverage lost: adsb.lol takes over after the preference window.
	if r := fix(8000, SourceADSBLol); r != Accepted {
		t.Fatalf("adsb.lol after own went quiet: %s", r)
	}
	if out := tr.Emit(); len(out) != 1 || out[0].Source != SourceADSBLol {
		t.Fatalf("adsb.lol emit: %+v", out)
	}
}

func TestOutliersAndRestart(t *testing.T) {
	tr := New(nil)
	ts := t0
	fix := func(lat, lon float64) Result {
		ts = ts.Add(time.Second)
		return tr.Ingest(Obs{Icao24: "a1f07c", Ts: ts, Lat: lat, Lon: lon, AltFt: p(5000), Source: SourceOwn})
	}
	for range 10 {
		fix(37.6, -122.3)
	}
	if r := fix(37.9, -122.3); r != Outlier { // 33 km jump in one second
		t.Fatalf("jump: %s", r)
	}
	if r := fix(37.6, -122.3); r != Accepted {
		t.Fatalf("back on track: %s", r)
	}
	// Three consecutive consistent far fixes mean the old track was wrong.
	fix(38.5, -121.0)
	fix(38.5, -121.0)
	if r := fix(38.5, -121.0); r != Started {
		t.Fatalf("persistent new position: %s", r)
	}
	// A gap longer than StaleAfter restarts the filter instead of gating against a stale guess.
	ts = ts.Add(2 * time.Minute)
	if r := tr.Ingest(Obs{Icao24: "a1f07c", Ts: ts, Lat: 36.0, Lon: -120.0, Source: SourceOwn}); r != Started {
		t.Fatalf("after gap: %s", r)
	}
	if n := tr.Sweep(ts.Add(61 * time.Second)); n != 1 || tr.Len() != 0 {
		t.Fatalf("sweep removed %d, left %d", n, tr.Len())
	}
}

type step struct {
	s        int
	lat, lon float64
	alt      int
	gs       float64
	ground   bool
}

// fly interpolates a track (like the simulator) at 1 Hz and returns the phase per second.
func fly(t *testing.T, steps []step) []string {
	t.Helper()
	tr := New([]Airport{ksfo})
	var phases []string
	for i := 0; i+1 < len(steps); i++ {
		a, b := steps[i], steps[i+1]
		for s := a.s; s < b.s; s++ {
			f := float64(s-a.s) / float64(b.s-a.s)
			alt := int(math.Round(float64(a.alt) + f*float64(b.alt-a.alt)))
			vr := int(math.Round(float64(b.alt-a.alt) / float64(b.s-a.s) * 60))
			o := Obs{Icao24: "abcdef", Ts: t0.Add(time.Duration(s) * time.Second), Lat: a.lat + f*(b.lat-a.lat),
				Lon: a.lon + f*(b.lon-a.lon), AltFt: p(alt), GsKt: p(a.gs + f*(b.gs-a.gs)), VrateFpm: p(vr),
				OnGround: a.ground, Source: SourceOwn}
			tr.Ingest(o)
			out := tr.Emit()
			if len(out) != 1 {
				t.Fatalf("second %d: emitted %d", s, len(out))
			}
			phases = append(phases, out[0].Phase)
		}
	}
	return phases
}

// sequence collapses consecutive duplicates.
func sequence(ph []string) []string {
	var out []string
	for _, x := range ph {
		if len(out) == 0 || out[len(out)-1] != x {
			out = append(out, x)
		}
	}
	return out
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestPhaseArrival(t *testing.T) {
	// normal_tower UAL574, preceded by a descent from altitude far out.
	got := sequence(fly(t, []step{
		{0, 37.30, -121.80, 12000, 280, false},
		{120, 37.5654, -122.2454, 1900, 150, false},
		{180, 37.5963, -122.3200, 640, 145, false},
		{212, 37.6117, -122.3573, 20, 138, false},
		{215, 37.6125, -122.3590, 13, 130, true},
		{230, 37.6194, -122.3759, 13, 45, true},
		{255, 37.6210, -122.3797, 13, 15, true},
		{300, 37.6175, -122.3865, 13, 0, true},
	}))
	want := []string{Descent, Approach, Landing, Ground}
	if !equal(got, want) {
		t.Fatalf("arrival phases %v, want %v", got, want)
	}
}

func TestPhaseDeparture(t *testing.T) {
	// normal_tower ASA331.
	got := sequence(fly(t, []step{
		{0, 37.6050, -122.3828, 13, 0, true},
		{60, 37.6066, -122.3816, 13, 5, true},
		{88, 37.6213, -122.3717, 13, 150, true},
		{120, 37.6507, -122.3520, 1800, 175, false},
		{160, 37.6802, -122.3322, 3500, 210, false},
		{200, 37.7100, -122.3050, 5000, 240, false},
		{400, 38.2, -121.8, 33000, 450, false},
		{600, 38.9, -121.0, 33000, 460, false},
	}))
	want := []string{Ground, Takeoff, Climb, Cruise}
	if !equal(got, want) {
		t.Fatalf("departure phases %v, want %v", got, want)
	}
}

func TestPhaseHysteresis(t *testing.T) {
	var s phaseState
	if got := s.next(Cruise, false); got != Cruise {
		t.Fatal(got)
	}
	if got := s.next(Descent, false); got != Cruise {
		t.Fatalf("one noisy fix flipped the phase to %s", got)
	}
	if got := s.next(Cruise, false); got != Cruise {
		t.Fatal(got)
	}
	s.next(Descent, false)
	if got := s.next(Descent, false); got != Descent {
		t.Fatalf("two agreeing fixes: %s", got)
	}
	if got := s.next(Ground, true); got != Ground {
		t.Fatalf("touchdown is immediate: %s", got)
	}
}

func TestClassifyEdges(t *testing.T) {
	inf := math.Inf(1)
	cases := []struct {
		name string
		in   phaseInput
		want string
	}{
		{"no altitude airborne", phaseInput{airportNM: inf}, Unknown},
		{"taxi", phaseInput{onGround: true, gsKt: p(12.0), airportNM: 0}, Ground},
		{"no speed on ground", phaseInput{onGround: true, airportNM: 0}, Ground},
		{"takeoff roll", phaseInput{onGround: true, gsKt: p(120.0), prev: Ground}, Takeoff},
		{"rollout", phaseInput{onGround: true, gsKt: p(90.0), prev: Landing}, Landing},
		{"high descent far away", phaseInput{altFt: p(20000.0), vrateFpm: p(-1500.0), airportNM: inf}, Descent},
		{"descent near field", phaseInput{altFt: p(2500.0), vrateFpm: p(-800.0), airportNM: 8}, Approach},
		{"level on approach", phaseInput{altFt: p(3000.0), vrateFpm: p(0.0), airportNM: 10, prev: Approach}, Approach},
		{"level low away", phaseInput{altFt: p(3000.0), vrateFpm: p(0.0), airportNM: 40, prev: Climb}, Cruise},
		{"climb", phaseInput{altFt: p(8000.0), vrateFpm: p(2000.0), airportNM: 20}, Climb},
		{"high field elevation", phaseInput{altFt: p(5460.0), vrateFpm: p(-700.0), airportNM: 6, elevFt: 5400, prev: Approach}, Landing},
	}
	for _, c := range cases {
		if got := classify(c.in); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}

func TestRegistryFillAndRemove(t *testing.T) {
	tr := New(nil)
	tr.Ingest(Obs{Icao24: "a4c2f1", Ts: t0, Lat: 37.6, Lon: -122.3, Source: SourceOwn})
	tr.SetCategory("a4c2f1", p("B738"), p("A3"))
	out := tr.Emit()
	if len(out) != 1 || *out[0].TypeCode != "B738" || *out[0].Category != "A3" || out[0].Phase != Unknown {
		t.Fatalf("%+v", out)
	}
	tr.Remove("a4c2f1")
	if tr.Len() != 0 {
		t.Fatal("not removed")
	}
}

func TestBatchCatchUpKeepsEverySecond(t *testing.T) {
	tr := New(nil)
	for ms := 0; ms < 5000; ms += 500 { // ten fixes over five seconds, no Emit in between
		lat, lon := line(37.6, -122.3, 150, 90, float64(ms)/1000)
		tr.Ingest(Obs{Icao24: "a4c2f1", Ts: t0.Add(time.Duration(ms) * time.Millisecond), Lat: lat, Lon: lon,
			GsKt: p(150.0), TrackDeg: p(90.0), Source: SourceOwn})
	}
	out := tr.Emit()
	if len(out) != 5 {
		t.Fatalf("emitted %d points, want one per second (5)", len(out))
	}
	for i, f := range out {
		if !f.Ts.Equal(t0.Add(time.Duration(i) * time.Second)) {
			t.Fatalf("point %d at %v", i, f.Ts)
		}
	}
	tr.Remove("a4c2f1")
	if len(tr.Emit()) != 0 {
		t.Fatal("removed aircraft emitted")
	}
}
