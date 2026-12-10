// Package timeline compiles a scenario plus its rendered audio into an ordered list of protocol
// events with times relative to the scenario start.
package timeline

import (
	"fmt"
	"math"
	"sort"

	"github.com/squelch/squelch/packages/edgekit/proto"
	"github.com/squelch/squelch/tools/simulator/internal/render"
	"github.com/squelch/squelch/tools/simulator/internal/scenario"
)

// Kind of event.
type Kind int

const (
	Open Kind = iota
	Audio
	Close
	ADSB
	Health
)

const (
	frameMs        = 20
	minGapMs       = 600 // gap enforced between transmissions on one frequency
	adsbIntervalMs = 1000
	healthEveryMs  = 5000
)

// Event is one thing the receiver emits at T ms after the scenario start. Times inside ADSB
// messages are relative too; the runner adds the epoch.
type Event struct {
	T      int64
	Kind   Kind
	Feed   string // feed id
	Packet []byte
	Reason string
	RSSI   float64
	Stuck  bool // belongs to a stuck carrier (can be ended early by a resquelch command)
	ADSB   []proto.ADSBMessage
	Health *proto.Health
	Tx     int // transmission index, -1 for none
}

// Truth is the ground truth for one transmission (who spoke, which aircraft), for labelling and
// attribution tests.
type Truth struct {
	Tx        int    `json:"tx"`
	FeedID    string `json:"feed_id"`
	FeedLabel string `json:"feed_label"`
	StartMs   int64  `json:"start_ms"` // relative; the runner writes absolute ts_ms
	EndMs     int64  `json:"end_ms"`
	Speaker   string `json:"speaker_role"`
	Callsign  string `json:"callsign,omitempty"`
	Icao24    string `json:"icao24,omitempty"`
	Text      string `json:"text,omitempty"`
}

// Timeline is a compiled scenario.
type Timeline struct {
	Events     []Event
	Truth      []Truth
	DurationMs int64
	Warnings   []string
}

type interval struct{ from, to int64 }

// Build compiles s. audio[i] is the rendered audio for s.Transmissions[i]; carrier[i] is the
// noise loop for s.Faults[i] when it is a stuck carrier.
func Build(s *scenario.Scenario, audio []render.Audio, carrier map[int]render.Audio) (*Timeline, error) {
	if len(audio) != len(s.Transmissions) {
		return nil, fmt.Errorf("have audio for %d of %d transmissions", len(audio), len(s.Transmissions))
	}
	tl := &Timeline{DurationMs: int64(s.DurationS * 1000)}
	busy := map[string]int64{}
	reserved := map[string][]interval{} // stuck carriers
	open := map[string][]interval{}
	forcedAt := map[string]int64{}

	// Stuck carriers first, so transmissions on that feed are scheduled around them.
	for i, f := range s.Faults {
		if f.Kind != scenario.FaultStuckCarrier {
			continue
		}
		feed, _ := s.FeedByLabel(f.Feed)
		pk := carrier[i].Packets
		if len(pk) == 0 {
			return nil, fmt.Errorf("fault %d: no carrier audio", i)
		}
		start := int64(f.At * 1000)
		lenMs := int64(math.Min(f.DurationS, scenario.StuckLimitS) * 1000)
		reason := proto.CloseSquelch
		if f.DurationS > scenario.StuckLimitS {
			reason = proto.CloseForcedResquelch
			forcedAt[feed.ID] = start + lenMs
		}
		tl.Events = append(tl.Events, Event{T: start, Kind: Open, Feed: feed.ID, RSSI: -48, Stuck: true, Tx: -1})
		n := int(lenMs / frameMs)
		for k := 0; k < n; k++ {
			tl.Events = append(tl.Events, Event{T: start + int64(k)*frameMs, Kind: Audio, Feed: feed.ID, Packet: pk[k%len(pk)], Stuck: true, Tx: -1})
		}
		end := start + int64(n)*frameMs
		tl.Events = append(tl.Events, Event{T: end, Kind: Close, Feed: feed.ID, Reason: reason, Stuck: true, Tx: -1})
		open[feed.ID] = append(open[feed.ID], interval{start, end})
		reserved[feed.ID] = append(reserved[feed.ID], interval{start, end})
	}

	for i, t := range s.Transmissions {
		feed, _ := s.FeedByLabel(t.Feed)
		a := audio[i]
		if len(a.Packets) == 0 {
			return nil, fmt.Errorf("transmission %d: empty audio", i)
		}
		start := int64(t.At * 1000)
		if b, ok := busy[feed.ID]; ok && start < b+minGapMs {
			start = b + minGapMs
		}
		// Never key up over a stuck carrier on the same frequency.
		for moved := true; moved; {
			moved = false
			for _, iv := range reserved[feed.ID] {
				if start < iv.to+minGapMs && start+a.DurationMs()+minGapMs > iv.from {
					start, moved = iv.to+minGapMs, true
				}
			}
		}
		if at := int64(t.At * 1000); start != at {
			tl.Warnings = append(tl.Warnings, fmt.Sprintf("transmission %d on %s moved from %.1fs to %.1fs (frequency busy)",
				i, t.Feed, t.At, float64(start)/1000))
		}
		end := start + a.DurationMs()
		if end > tl.DurationMs {
			return nil, fmt.Errorf("transmission %d on %s ends at %.1fs, after duration_s %.0f; lengthen the scenario or move it",
				i, t.Feed, float64(end)/1000, s.DurationS)
		}
		busy[feed.ID] = end
		open[feed.ID] = append(open[feed.ID], interval{start, end})
		tl.Events = append(tl.Events, Event{T: start, Kind: Open, Feed: feed.ID, RSSI: rssi(i), Tx: i})
		for k, p := range a.Packets {
			tl.Events = append(tl.Events, Event{T: start + int64(k)*frameMs, Kind: Audio, Feed: feed.ID, Packet: p, Tx: i})
		}
		tl.Events = append(tl.Events, Event{T: end, Kind: Close, Feed: feed.ID, Reason: proto.CloseSquelch, Tx: i})

		tr := Truth{Tx: i, FeedID: feed.ID, FeedLabel: feed.Label, StartMs: start, EndMs: end, Speaker: t.Speaker, Callsign: t.Callsign, Text: t.Text}
		if ac, ok := s.AircraftByCallsign(t.Callsign); ok {
			tr.Icao24 = ac.Icao24
		}
		tl.Truth = append(tl.Truth, tr)
	}

	for t := int64(0); t < tl.DurationMs; t += adsbIntervalMs {
		if msgs := positions(s, t); len(msgs) > 0 {
			for len(msgs) > 0 {
				n := min(len(msgs), proto.MaxADSBPerFrame)
				tl.Events = append(tl.Events, Event{T: t, Kind: ADSB, ADSB: msgs[:n], Tx: -1})
				msgs = msgs[n:]
			}
		}
	}
	for t := int64(healthEveryMs); t <= tl.DurationMs; t += healthEveryMs {
		tl.Events = append(tl.Events, Event{T: t, Kind: Health, Health: health(s, t, open, forcedAt), Tx: -1})
	}

	// Stable order: by time, then close before open (so back-to-back calls on one feed are
	// well-formed), then everything else in insertion order.
	rank := func(k Kind) int {
		switch k {
		case Close:
			return 0
		case Open:
			return 1
		case Audio:
			return 2
		}
		return 3
	}
	sort.SliceStable(tl.Events, func(i, j int) bool {
		a, b := tl.Events[i], tl.Events[j]
		if a.T != b.T {
			return a.T < b.T
		}
		return rank(a.Kind) < rank(b.Kind)
	})
	return tl, nil
}

func rssi(i int) float64 { return -62 + float64((i*7)%9) }

func health(s *scenario.Scenario, t int64, open map[string][]interval, forcedAt map[string]int64) *proto.Health {
	h := &proto.Health{CPUTempC: 47 + float64(t)/600000, DiskFreeMB: 51200, UptimeS: 3600 + t/1000, ClockOffsetMs: 3}
	for _, f := range s.Feeds {
		var covered int64
		for _, iv := range open[f.ID] {
			lo, hi := max(iv.from, t-healthEveryMs), min(iv.to, t)
			if hi > lo {
				covered += hi - lo
			}
		}
		hf := proto.HealthFeed{
			FeedID:         f.ID,
			SNRDB:          math.Round((18+2*math.Sin(float64(t)/30000))*10) / 10,
			SquelchDuty:    math.Round(float64(covered)/healthEveryMs*1000) / 1000,
			NoiseFloorDBFS: -96,
		}
		if fa, ok := forcedAt[f.ID]; ok && t >= fa {
			hf.StuckSquelch, hf.SquelchOffsetDB = true, 3
		}
		h.Feeds = append(h.Feeds, hf)
	}
	return h
}

// PositionsAt returns every aircraft position at t ms after the scenario start (TsMs = t).
func PositionsAt(s *scenario.Scenario, t int64) []proto.ADSBMessage { return positions(s, t) }

func positions(s *scenario.Scenario, t int64) []proto.ADSBMessage {
	var out []proto.ADSBMessage
	ts := float64(t) / 1000
	for _, a := range s.Aircraft {
		w := a.Track
		if len(w) > 1 && (ts < w[0].T || ts > w[len(w)-1].T) {
			continue
		}
		m := interpolate(a, ts)
		m.TsMs = t
		out = append(out, m)
	}
	return out
}

func interpolate(a scenario.Aircraft, ts float64) proto.ADSBMessage {
	w := a.Track
	cs := a.Callsign
	m := proto.ADSBMessage{Icao24: a.Icao24, Callsign: &cs}
	i := 0
	for i+1 < len(w) && w[i+1].T <= ts {
		i++
	}
	cur := w[i]
	squawk := ""
	for k := 0; k <= i; k++ {
		if w[k].Squawk != "" {
			squawk = w[k].Squawk
		}
	}
	if squawk != "" {
		m.Squawk = &squawk
	}
	if i+1 >= len(w) {
		m.Lat, m.Lon, m.OnGround = cur.Lat, cur.Lon, cur.OnGround
		m.AltFt, m.GsKt = cur.AltFt, cur.GsKt
		if i > 0 {
			tr := bearing(w[i-1].Lat, w[i-1].Lon, cur.Lat, cur.Lon)
			m.TrackDeg = &tr
		}
		return m
	}
	next := w[i+1]
	f := (ts - cur.T) / (next.T - cur.T)
	m.Lat = round6(cur.Lat + f*(next.Lat-cur.Lat))
	m.Lon = round6(cur.Lon + f*(next.Lon-cur.Lon))
	m.OnGround = cur.OnGround
	if cur.AltFt != nil && next.AltFt != nil {
		alt := int(math.Round(float64(*cur.AltFt) + f*float64(*next.AltFt-*cur.AltFt)))
		m.AltFt = &alt
		vr := int(math.Round(float64(*next.AltFt-*cur.AltFt) / ((next.T - cur.T) / 60)))
		m.VrateFpm = &vr
	} else if cur.AltFt != nil {
		m.AltFt = cur.AltFt
	}
	if cur.GsKt != nil && next.GsKt != nil {
		gs := math.Round((*cur.GsKt+f*(*next.GsKt-*cur.GsKt))*10) / 10
		m.GsKt = &gs
	} else if cur.GsKt != nil {
		m.GsKt = cur.GsKt
	}
	if cur.Lat != next.Lat || cur.Lon != next.Lon {
		tr := bearing(cur.Lat, cur.Lon, next.Lat, next.Lon)
		m.TrackDeg = &tr
	}
	return m
}

func round6(v float64) float64 { return math.Round(v*1e6) / 1e6 }

// bearing is the initial great-circle course in degrees true, rounded to 0.1.
func bearing(lat1, lon1, lat2, lon2 float64) float64 {
	r := math.Pi / 180
	y := math.Sin((lon2-lon1)*r) * math.Cos(lat2*r)
	x := math.Cos(lat1*r)*math.Sin(lat2*r) - math.Sin(lat1*r)*math.Cos(lat2*r)*math.Cos((lon2-lon1)*r)
	b := math.Mod(math.Atan2(y, x)/r+360, 360)
	return math.Round(b*10) / 10
}
