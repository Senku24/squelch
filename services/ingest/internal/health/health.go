// Package health derives feed state from edge traffic (docs/BACKEND.md §4):
//   - offline: no audio or health for 20 s;
//   - degraded: squelch duty over 80% for 60 s, a carrier open over 60 s, or a forced re-squelch
//     in the last 60 s (stuck squelch; the app auto-mutes);
//   - live otherwise.
//
// State changes are emitted at once; live and degraded states are re-emitted every 30 s with
// fresh duty and SNR. Emissions upsert feed_status and publish feed.health.
package health

import (
	"sync"
	"time"

	"github.com/squelch/squelch/services/ingest/internal/store"
)

const (
	OfflineAfter = 20 * time.Second
	DutyLimit    = 0.8
	DutyFor      = 60 * time.Second
	LongCarrier  = 60 * time.Second
	ForcedHold   = 60 * time.Second
	Republish    = 30 * time.Second
)

// States.
const (
	Live     = "live"
	Degraded = "degraded"
	Offline  = "offline"
)

type feed struct {
	lastPacket    time.Time
	duty, snr     *float64
	dutyHighSince time.Time
	openSince     time.Time
	lastForced    time.Time
	state         string
	lastEmit      time.Time
	connected     bool
}

// Tracker tracks feeds owned by this instance.
type Tracker struct {
	mu    sync.Mutex
	feeds map[string]*feed
	now   func() time.Time
	emit  func(store.FeedStatus)
	// OwnedElsewhere reports that another instance took the feed over; this tracker then stops
	// tracking it instead of declaring it offline.
	OwnedElsewhere func(feedID string) bool
}

// New returns a tracker that calls emit on state changes (outside its lock).
func New(emit func(store.FeedStatus), now func() time.Time) *Tracker {
	if now == nil {
		now = time.Now
	}
	return &Tracker{feeds: map[string]*feed{}, now: now, emit: emit}
}

func (t *Tracker) get(id string) *feed {
	f := t.feeds[id]
	if f == nil {
		f = &feed{}
		t.feeds[id] = f
	}
	return f
}

// Connected marks a feed as served by a live session.
func (t *Tracker) Connected(id string) {
	t.mu.Lock()
	f := t.get(id)
	f.connected = true
	f.lastPacket = t.now()
	t.mu.Unlock()
	t.Tick()
}

// Disconnected marks the end of a feed's session; it goes offline OfflineAfter its last packet.
func (t *Tracker) Disconnected(id string) {
	t.mu.Lock()
	if f := t.feeds[id]; f != nil {
		f.connected, f.openSince = false, time.Time{}
	}
	t.mu.Unlock()
}

// Packet records audio arrival.
func (t *Tracker) Packet(id string) {
	t.mu.Lock()
	t.get(id).lastPacket = t.now()
	t.mu.Unlock()
}

// Health records a health frame.
func (t *Tracker) Health(id string, duty, snr float64) {
	t.mu.Lock()
	f := t.get(id)
	now := t.now()
	f.lastPacket, f.duty, f.snr = now, &duty, &snr
	switch {
	case duty <= DutyLimit:
		f.dutyHighSince = time.Time{}
	case f.dutyHighSince.IsZero():
		f.dutyHighSince = now
	}
	t.mu.Unlock()
	t.Tick()
}

// CarrierOpen and CarrierClose track carrier length and forced re-squelches.
func (t *Tracker) CarrierOpen(id string) {
	t.mu.Lock()
	f := t.get(id)
	f.openSince, f.lastPacket = t.now(), t.now()
	t.mu.Unlock()
}

func (t *Tracker) CarrierClose(id string, forced bool) {
	t.mu.Lock()
	f := t.get(id)
	f.openSince, f.lastPacket = time.Time{}, t.now()
	if forced {
		f.lastForced = t.now()
	}
	t.mu.Unlock()
	t.Tick()
}

func (t *Tracker) state(f *feed, now time.Time) string {
	switch {
	case now.Sub(f.lastPacket) > OfflineAfter:
		return Offline
	case !f.dutyHighSince.IsZero() && now.Sub(f.dutyHighSince) >= DutyFor,
		!f.openSince.IsZero() && now.Sub(f.openSince) > LongCarrier,
		!f.lastForced.IsZero() && now.Sub(f.lastForced) < ForcedHold:
		return Degraded
	}
	return Live
}

// Tick evaluates every feed; call it every few seconds.
func (t *Tracker) Tick() {
	var out []store.FeedStatus
	var check []string
	t.mu.Lock()
	now := t.now()
	for id, f := range t.feeds {
		s := t.state(f, now)
		if s == Offline && !f.connected && f.state != Offline {
			check = append(check, id)
		}
		if s == f.state && (s == Offline || now.Sub(f.lastEmit) < Republish) {
			continue
		}
		f.state, f.lastEmit = s, now
		out = append(out, store.FeedStatus{FeedID: id, State: s, LastPacketAt: f.lastPacket, SquelchDuty: f.duty, SNRDB: f.snr})
	}
	t.mu.Unlock()
	if len(check) > 0 && t.OwnedElsewhere != nil {
		drop := map[string]bool{}
		for _, id := range check {
			if t.OwnedElsewhere(id) {
				drop[id] = true
			}
		}
		if len(drop) > 0 {
			t.mu.Lock()
			for id := range drop {
				delete(t.feeds, id)
			}
			t.mu.Unlock()
			kept := out[:0]
			for _, s := range out {
				if !drop[s.FeedID] {
					kept = append(kept, s)
				}
			}
			out = kept
		}
	}
	for _, s := range out {
		t.emit(s)
	}
}

// State returns a feed's last emitted state ("" if unknown).
func (t *Tracker) State(id string) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if f := t.feeds[id]; f != nil {
		return f.state
	}
	return ""
}

// Payload is the feed.health message body (contracts/events.md).
type Payload struct {
	SchemaVersion int      `json:"schema_version"`
	FeedID        string   `json:"feed_id"`
	State         string   `json:"state"`
	LastPacketAt  *string  `json:"last_packet_at"`
	SquelchDuty   *float64 `json:"squelch_duty"`
	SNRDB         *float64 `json:"snr_db"`
}

// NewPayload converts a feed_status row to the feed.health payload.
func NewPayload(s store.FeedStatus) Payload {
	p := Payload{SchemaVersion: 1, FeedID: s.FeedID, State: s.State, SquelchDuty: s.SquelchDuty, SNRDB: s.SNRDB}
	if !s.LastPacketAt.IsZero() {
		ts := s.LastPacketAt.UTC().Format("2006-01-02T15:04:05.000Z")
		p.LastPacketAt = &ts
	}
	return p
}

// PacketAges returns, per tracked feed, the time since its last audio or health frame
// (feed_last_packet_age_seconds).
func (t *Tracker) PacketAges() map[string]time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	out := make(map[string]time.Duration, len(t.feeds))
	for id, f := range t.feeds {
		out[id] = now.Sub(f.lastPacket)
	}
	return out
}
