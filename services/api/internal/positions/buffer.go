// Package positions keeps the recent fused ADS-B picture for the WebSocket gateway: the latest
// state of every aircraft plus enough history (one point per aircraft per second) to serve a
// view as it was up to free_delay_seconds ago (contracts/websocket.md "Positions delivery").
//
// Fused positions arrive from topic positions.fused (KafkaSource) or, in tests, straight through
// Buffer.Ingest. Blocked aircraft (LADD, owner and privacy requests) are dropped on the way in,
// purged when the block list refreshes, and filtered again at send time by the gateway.
package positions

import (
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	contracts "github.com/squelch/squelch/packages/contracts/go"
)

// Aircraft is one fused position as the gateway sends it.
type Aircraft struct {
	Icao24   string
	Ts       time.Time
	Lat, Lon float64
	AltFt    *int
	GsKt     *float64
	TrackDeg *float64
	OnGround bool
	Callsign *string
	Category *string
	TypeCode *string
}

// Wire converts to the contract shape.
func (a Aircraft) Wire() contracts.WsPositionAircraft {
	return contracts.WsPositionAircraft{
		Icao24: a.Icao24, Callsign: a.Callsign, Lat: a.Lat, Lon: a.Lon, AltFt: a.AltFt, GsKt: a.GsKt,
		TrackDeg: a.TrackDeg, OnGround: a.OnGround, Category: a.Category, TypeCode: a.TypeCode,
	}
}

// Defaults (contracts/websocket.md): aircraft not heard for 30 s are left out.
const (
	DefaultStale = 30 * time.Second
	maxFuture    = 10 * time.Second // fused ts further ahead than this is a clock fault: dropped
)

var icaoRe = regexp.MustCompile(`^[0-9a-f]{6}$`)

// ValidICAO reports whether s is a lowercase 24-bit ICAO address.
func ValidICAO(s string) bool { return icaoRe.MatchString(s) }

// Options configure a Buffer.
type Options struct {
	Keep  time.Duration    // history kept per aircraft; must cover the longest delay + Stale
	Stale time.Duration    // default DefaultStale
	Now   func() time.Time // default time.Now
}

// Buffer is safe for concurrent use.
type Buffer struct {
	keep, stale time.Duration
	now         func() time.Time

	mu      sync.RWMutex
	tracks  map[string][]Aircraft // per icao24, ascending Ts, at most one point per second
	blocked map[string]bool
	ready   bool // false until the first block list load: fail closed
}

// NewBuffer returns an empty buffer. It drops everything until SetBlocked is called once.
func NewBuffer(o Options) *Buffer {
	if o.Stale <= 0 {
		o.Stale = DefaultStale
	}
	if o.Keep <= 0 {
		o.Keep = 60*time.Second + o.Stale + 10*time.Second
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Buffer{keep: o.Keep, stale: o.Stale, now: o.Now, tracks: map[string][]Aircraft{}}
}

// Ingest adds one fused position. It reports whether the position was kept.
func (b *Buffer) Ingest(m contracts.TopicPositionFused) bool {
	icao := strings.ToLower(strings.TrimSpace(m.Icao24))
	now := b.now()
	switch {
	case m.SchemaVersion != 1, !ValidICAO(icao), m.Ts.IsZero(),
		m.Lat < -90 || m.Lat > 90, m.Lon < -180 || m.Lon > 180:
		ingested.WithLabelValues("invalid").Inc()
		return false
	case m.Ts.After(now.Add(maxFuture)), m.Ts.Before(now.Add(-b.keep)):
		ingested.WithLabelValues("out_of_window").Inc()
		return false
	}
	a := Aircraft{Icao24: icao, Ts: m.Ts, Lat: m.Lat, Lon: m.Lon, AltFt: m.AltFt, GsKt: m.GsKt, TrackDeg: m.TrackDeg,
		OnGround: m.OnGround, Callsign: trimmed(m.Callsign), Category: m.Category, TypeCode: m.TypeCode}

	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.ready || b.blocked[icao] {
		ingested.WithLabelValues("blocked").Inc()
		return false
	}
	b.tracks[icao] = insert(b.tracks[icao], a)
	ingested.WithLabelValues("ok").Inc()
	return true
}

func trimmed(s *string) *string {
	if s == nil {
		return nil
	}
	v := strings.TrimSpace(*s)
	if v == "" {
		return nil
	}
	return &v
}

// insert keeps pts sorted by Ts with at most one point per wall-clock second (the newest).
func insert(pts []Aircraft, a Aircraft) []Aircraft {
	sec := a.Ts.Unix()
	n := len(pts)
	if n == 0 || pts[n-1].Ts.Unix() < sec { // common case: newer second
		return append(pts, a)
	}
	i := sort.Search(n, func(i int) bool { return pts[i].Ts.Unix() >= sec })
	if i < n && pts[i].Ts.Unix() == sec {
		if !a.Ts.Before(pts[i].Ts) {
			pts[i] = a
		}
		return pts
	}
	pts = append(pts, Aircraft{})
	copy(pts[i+1:], pts[i:])
	pts[i] = a
	return pts
}

// View returns every aircraft as it was at time at: its latest point with Ts <= at, left out
// when that point is older than Stale or the aircraft is blocked.
func (b *Buffer) View(at time.Time) []Aircraft {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make([]Aircraft, 0, len(b.tracks))
	for icao, pts := range b.tracks {
		if b.blocked[icao] {
			continue
		}
		i := sort.Search(len(pts), func(i int) bool { return pts[i].Ts.After(at) }) - 1
		if i < 0 || at.Sub(pts[i].Ts) > b.stale {
			continue
		}
		out = append(out, pts[i])
	}
	return out
}

// Blocked reports whether icao24 is on the current block list.
func (b *Buffer) Blocked(icao24 string) bool {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return !b.ready || b.blocked[strings.ToLower(icao24)]
}

// SetBlocked replaces the block list and purges blocked aircraft from the buffer.
func (b *Buffer) SetBlocked(set map[string]bool) {
	norm := make(map[string]bool, len(set))
	for k, v := range set {
		if v {
			norm[strings.ToLower(k)] = true
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.blocked, b.ready = norm, true
	for icao := range b.tracks {
		if norm[icao] {
			delete(b.tracks, icao)
		}
	}
}

// Prune drops history older than Keep and returns the number of aircraft still held.
func (b *Buffer) Prune() int {
	cut := b.now().Add(-b.keep)
	b.mu.Lock()
	defer b.mu.Unlock()
	for icao, pts := range b.tracks {
		i := sort.Search(len(pts), func(i int) bool { return !pts[i].Ts.Before(cut) })
		switch {
		case i == len(pts):
			delete(b.tracks, icao)
		case i > 0:
			b.tracks[icao] = append(pts[:0:0], pts[i:]...)
		}
	}
	n := len(b.tracks)
	bufferAircraft.Set(float64(n))
	return n
}

// Len is the number of aircraft held.
func (b *Buffer) Len() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.tracks)
}
