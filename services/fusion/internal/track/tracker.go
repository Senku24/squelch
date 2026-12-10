// Package track fuses ADS-B fixes per aircraft: dedupe by icao24 and time (own receivers win
// over adsb.lol), constant-velocity Kalman smoothing, outlier rejection, phase of flight, and a
// 1 Hz output grid (one fused position per aircraft per whole second).
package track

import (
	"math"
	"time"
)

// Sources.
const (
	SourceOwn     = "own"
	SourceADSBLol = "adsblol"
)

// Obs is one raw fix (positions.raw).
type Obs struct {
	Icao24       string
	Ts           time.Time
	Lat, Lon     float64
	AltFt        *int
	GsKt         *float64
	TrackDeg     *float64
	VrateFpm     *int
	Squawk       *string
	Callsign     *string
	OnGround     bool
	Source       string
	Registration *string
	TypeCode     *string
	Category     *string
}

// Fused is one smoothed position on the 1 Hz grid (positions.fused, aircraft_position).
type Fused struct {
	Icao24   string
	Ts       time.Time
	Lat, Lon float64
	AltFt    *int
	GsKt     *float64
	TrackDeg *float64
	VrateFpm *int
	Squawk   *string
	Callsign *string
	OnGround bool
	Phase    string
	Source   string
	Category *string
	TypeCode *string
}

// Result classifies what Ingest did with a fix.
type Result string

const (
	Accepted   Result = "accepted"
	Started    Result = "started"   // first fix, or first after a gap: filter (re)initialised
	Duplicate  Result = "duplicate" // same aircraft, same time (another receiver or a replay)
	OutOfOrder Result = "out_of_order"
	Superseded Result = "superseded" // adsb.lol fix while our own receivers cover the aircraft
	Outlier    Result = "outlier"    // implausible jump; dropped
)

const (
	dupWindow     = 50 * time.Millisecond
	ownPreference = 5 * time.Second // adsb.lol fixes within this of an own fix are dropped
	maxRejects    = 3               // consecutive outliers before the track restarts on the new fix
	slowKt        = 5.0             // below this the filtered track angle is noise
)

type aircraft struct {
	h        *cv2
	v        *cv1
	lastTs   time.Time
	altTs    time.Time
	ownTs    time.Time
	emitted  time.Time
	dirty    bool
	rejects  int
	onGround bool
	source   string

	altRaw   *int
	vrate    *int
	trackRaw *float64
	callsign *string
	squawk   *string
	category *string
	typeCode *string
	phase    phaseState
}

// Tracker holds the live tracks. It is not safe for concurrent use.
type Tracker struct {
	Airports   []Airport
	StaleAfter time.Duration // gap that restarts a track and age that removes it (default 60 s)
	tracks     map[string]*aircraft
	outbox     []Fused // grid points completed by a fix in a later second, not yet emitted
}

// New returns an empty tracker.
func New(airports []Airport) *Tracker {
	return &Tracker{Airports: airports, StaleAfter: 60 * time.Second, tracks: map[string]*aircraft{}}
}

// Len is the number of live tracks.
func (t *Tracker) Len() int { return len(t.tracks) }

// Remove drops a track and its unemitted points (block-list purge).
func (t *Tracker) Remove(icao string) {
	delete(t.tracks, icao)
	kept := t.outbox[:0]
	for _, f := range t.outbox {
		if f.Icao24 != icao {
			kept = append(kept, f)
		}
	}
	t.outbox = kept
}

// closeSecond queues the grid point of the last fix's second once a fix from a later second
// arrives, so a batch of fixes (catch-up after a restart) still yields one row per second.
func (t *Tracker) closeSecond(icao string, a *aircraft, next time.Time) {
	if a.dirty && next.Truncate(time.Second).After(a.lastTs.Truncate(time.Second)) {
		if f, ok := t.emitOne(icao, a); ok {
			t.outbox = append(t.outbox, f)
		}
	}
}

// Ingest folds one fix into its track.
func (t *Tracker) Ingest(o Obs) Result {
	a := t.tracks[o.Icao24]
	if a == nil {
		a = &aircraft{}
		t.tracks[o.Icao24] = a
		t.start(a, o)
		return Started
	}
	if o.Source == SourceADSBLol && !a.ownTs.IsZero() && absDur(o.Ts.Sub(a.ownTs)) < ownPreference {
		return Superseded
	}
	d := o.Ts.Sub(a.lastTs)
	switch {
	case absDur(d) <= dupWindow:
		return Duplicate
	case d < 0:
		return OutOfOrder
	case d > t.StaleAfter:
		t.closeSecond(o.Icao24, a, o.Ts)
		t.start(a, o)
		return Started
	}
	dt := d.Seconds()
	h := *a.h // predict on a copy: an outlier must not advance the filter
	h.predict(dt)
	sigma := math.Sqrt(h.p[0][0] + h.p[1][1])
	if h.innovation(o.Lat, o.Lon) > gateM+3*sigma {
		a.rejects++
		if a.rejects < maxRejects {
			return Outlier
		}
		t.closeSecond(o.Icao24, a, o.Ts)
		t.start(a, o) // the old track was wrong (e.g. a bad first fix): follow the new one
		return Started
	}
	a.rejects = 0
	t.closeSecond(o.Icao24, a, o.Ts)
	h.measure(o.Lat, o.Lon, o.GsKt, o.TrackDeg)
	a.h = &h
	t.apply(a, o)
	return Accepted
}

func (t *Tracker) start(a *aircraft, o Obs) {
	a.h = newCV2(o.Lat, o.Lon)
	a.h.measure(o.Lat, o.Lon, o.GsKt, o.TrackDeg)
	a.v = nil
	a.rejects = 0
	a.phase = phaseState{}
	a.onGround = o.OnGround
	t.apply(a, o)
}

func (t *Tracker) apply(a *aircraft, o Obs) {
	if o.AltFt != nil {
		if a.v == nil {
			a.v = newCV1(float64(*o.AltFt))
			a.v.measure(float64(*o.AltFt), o.VrateFpm)
		} else {
			a.v.predict(o.Ts.Sub(a.altTs).Seconds())
			a.v.measure(float64(*o.AltFt), o.VrateFpm)
		}
		a.altTs = o.Ts
	}
	a.altRaw, a.vrate, a.trackRaw = o.AltFt, o.VrateFpm, o.TrackDeg
	if o.Callsign != nil {
		a.callsign = o.Callsign
	}
	if o.Squawk != nil {
		a.squawk = o.Squawk
	}
	if o.Category != nil {
		a.category = o.Category
	}
	if o.TypeCode != nil {
		a.typeCode = o.TypeCode
	}
	groundChanged := a.onGround != o.OnGround
	a.onGround = o.OnGround
	a.lastTs, a.source, a.dirty = o.Ts, o.Source, true
	if o.Source == SourceOwn {
		a.ownTs = o.Ts
	}

	_, _, gs, _ := a.h.stateAt(0)
	in := phaseInput{onGround: o.OnGround, gsKt: &gs, prev: a.phase.cur, airportNM: math.Inf(1)}
	if o.GsKt != nil {
		in.gsKt = o.GsKt
	}
	if a.v != nil {
		alt := a.v.x[0]
		vr := a.v.x[1] * 60
		if o.VrateFpm != nil {
			vr = float64(*o.VrateFpm)
		}
		in.altFt, in.vrateFpm = &alt, &vr
	}
	if ap, d := nearest(t.Airports, o.Lat, o.Lon); !math.IsInf(d, 1) {
		in.airportNM, in.elevFt = d, float64(ap.ElevationFt)
	}
	a.phase.next(classify(in), groundChanged)
}

// SetCategory fills registry data (type and emitter category) for a track that lacks it.
func (t *Tracker) SetCategory(icao string, typeCode, category *string) {
	if a := t.tracks[icao]; a != nil {
		if a.typeCode == nil {
			a.typeCode = typeCode
		}
		if a.category == nil {
			a.category = category
		}
	}
}

// Emit returns one fused position per aircraft for every whole second in which it received a
// fix and which it has not emitted yet. The position is the filter state at that whole second,
// so every aircraft shares one 1 Hz grid (replay alignment) and replays of the same input yield
// the same keys.
func (t *Tracker) Emit() []Fused {
	out := t.outbox
	t.outbox = nil
	for icao, a := range t.tracks {
		if f, ok := t.emitOne(icao, a); ok {
			out = append(out, f)
		}
	}
	return out
}

func (t *Tracker) emitOne(icao string, a *aircraft) (Fused, bool) {
	if !a.dirty {
		return Fused{}, false
	}
	a.dirty = false
	ts := a.lastTs.Truncate(time.Second)
	if !ts.After(a.emitted) {
		return Fused{}, false
	}
	a.emitted = ts
	dt := ts.Sub(a.lastTs).Seconds()
	lat, lon, gs, trk := a.h.stateAt(dt)
	f := Fused{
		Icao24: icao, Ts: ts, Lat: round(lat, 6), Lon: round(lon, 6), OnGround: a.onGround,
		Phase: a.phase.cur, Source: a.source, Callsign: a.callsign, Squawk: a.squawk,
		Category: a.category, TypeCode: a.typeCode,
	}
	if f.Phase == "" {
		f.Phase = Unknown
	}
	if a.onGround && gs < 1 {
		gs = 0
	}
	gs = round(gs, 1)
	f.GsKt = &gs
	if gs >= slowKt {
		trk = round(trk, 1)
		f.TrackDeg = &trk
	} else {
		f.TrackDeg = a.trackRaw
	}
	switch {
	case a.onGround:
		f.AltFt = a.altRaw
		zero := 0
		f.VrateFpm = &zero
	case a.v != nil:
		alt := int(math.Round(a.v.x[0] + a.v.x[1]*ts.Sub(a.altTs).Seconds()))
		vr := int(math.Round(a.v.x[1] * 60))
		if a.vrate != nil {
			vr = *a.vrate
		}
		f.AltFt, f.VrateFpm = &alt, &vr
	}
	return f, true
}

// Sweep removes tracks without a fix for StaleAfter and returns how many it removed.
func (t *Tracker) Sweep(now time.Time) int {
	n := 0
	for icao, a := range t.tracks {
		if now.Sub(a.lastTs) > t.StaleAfter {
			delete(t.tracks, icao)
			n++
		}
	}
	return n
}

func absDur(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}

func round(v float64, places int) float64 {
	p := math.Pow10(places)
	return math.Round(v*p) / p
}
