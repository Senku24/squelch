// Package pipeline turns positions.raw into positions.fused and aircraft_position rows.
//
// One goroutine polls the topic and folds every fix into the tracker; once per second it emits
// the 1 Hz grid, publishes positions.fused (the live map first), writes aircraft_position and
// only then commits the consumed offsets, so a crash replays fixes instead of losing them (the
// writes are idempotent on (icao24, ts)). Blocked aircraft are dropped on the way in and again
// on the way out, in case the block list changed in between.
package pipeline

import (
	"context"
	"encoding/json"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"

	contracts "github.com/squelch/squelch/packages/contracts/go"
	"github.com/squelch/squelch/services/fusion/internal/blocklist"
	"github.com/squelch/squelch/services/fusion/internal/metrics"
	"github.com/squelch/squelch/services/fusion/internal/store"
	"github.com/squelch/squelch/services/fusion/internal/track"
)

// Store is the database side.
type Store interface {
	InsertPositions(ctx context.Context, rows []track.Fused) (int64, error)
	Aircraft(ctx context.Context, icao string) (store.AircraftInfo, bool, error)
	CompleteAircraft(ctx context.Context, icao string, a store.AircraftInfo) (bool, error)
}

// Sink publishes positions.fused.
type Sink interface {
	Publish(ctx context.Context, rows []track.Fused) error
}

// Source is the positions.raw consumer.
type Source interface {
	// Poll returns raw message values; it returns early when ctx ends.
	Poll(ctx context.Context) ([][]byte, error)
	// Commit commits everything returned by Poll so far.
	Commit(ctx context.Context) error
}

var icaoRe = regexp.MustCompile(`^[0-9a-f]{6}$`)

const (
	maxFuture   = 30 * time.Second // fixes further ahead are a broken clock: dropped
	registryTTL = time.Hour
	negativeTTL = time.Minute
	writeChunk  = 5000
)

type regEntry struct {
	info    store.AircraftInfo
	expires time.Time
}

// Pipeline is safe for use by the poll loop plus a rebalance callback.
type Pipeline struct {
	Store      Store
	Sink       Sink
	Blocked    *blocklist.List
	Log        *slog.Logger
	Now        func() time.Time
	MaxPending int // fused rows kept while the database is down (default 200k)

	mu       sync.Mutex // tracker, registry, dataNow
	tracker  *track.Tracker
	registry map[string]regEntry
	dataNow  time.Time

	tickMu  sync.Mutex // pending, publishing order
	pending []track.Fused
}

// New returns a pipeline around tracker.
func New(tr *track.Tracker, st Store, sink Sink, bl *blocklist.List, log *slog.Logger) *Pipeline {
	return &Pipeline{Store: st, Sink: sink, Blocked: bl, Log: log, Now: time.Now, MaxPending: 200_000,
		tracker: tr, registry: map[string]regEntry{}}
}

// SetAirports replaces the phase-of-flight reference airports.
func (p *Pipeline) SetAirports(a []track.Airport) {
	p.mu.Lock()
	p.tracker.Airports = a
	p.mu.Unlock()
}

// Purge forgets aircraft that became blocked.
func (p *Pipeline) Purge(icao []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, i := range icao {
		p.tracker.Remove(i)
		delete(p.registry, i)
	}
}

// Handle decodes and folds one positions.raw value.
func (p *Pipeline) Handle(ctx context.Context, value []byte) {
	var m contracts.TopicPositionRaw
	if err := json.Unmarshal(value, &m); err != nil {
		metrics.PositionsIn.WithLabelValues("unknown", "invalid").Inc()
		return
	}
	src := m.Source
	if src != track.SourceOwn && src != track.SourceADSBLol {
		metrics.PositionsIn.WithLabelValues("unknown", "invalid").Inc()
		return
	}
	icao := strings.ToLower(m.Icao24)
	switch {
	case !icaoRe.MatchString(icao) || m.Lat < -90 || m.Lat > 90 || m.Lon < -180 || m.Lon > 180 || m.Ts.IsZero():
		metrics.PositionsIn.WithLabelValues(src, "invalid").Inc()
		return
	case p.Blocked.Blocked(icao, m.Registration):
		metrics.PositionsIn.WithLabelValues(src, "blocked").Inc()
		return
	case m.Ts.After(p.Now().Add(maxFuture)):
		metrics.PositionsIn.WithLabelValues(src, "future").Inc()
		return
	}
	o := track.Obs{
		Icao24: icao, Ts: m.Ts.UTC(), Lat: m.Lat, Lon: m.Lon, AltFt: m.AltFt, GsKt: m.GsKt, TrackDeg: m.TrackDeg,
		VrateFpm: m.VrateFpm, Squawk: m.Squawk, Callsign: m.Callsign, OnGround: m.OnGround, Source: src,
		Registration: m.Registration, TypeCode: m.TypeCode, Category: m.Category,
	}
	info := p.registryInfo(ctx, icao, o)
	p.mu.Lock()
	res := p.tracker.Ingest(o)
	if res == track.Started || res == track.Accepted {
		p.tracker.SetCategory(icao, info.TypeCode, info.Category)
		if o.Ts.After(p.dataNow) {
			p.dataNow = o.Ts
		}
	}
	p.mu.Unlock()
	metrics.PositionsIn.WithLabelValues(src, string(res)).Inc()
}

// registryInfo returns cached registry data, completing the registry from adsb.lol metadata.
func (p *Pipeline) registryInfo(ctx context.Context, icao string, o track.Obs) store.AircraftInfo {
	now := p.Now()
	p.mu.Lock()
	e, ok := p.registry[icao]
	p.mu.Unlock()
	if !ok || now.After(e.expires) {
		info, found, err := p.Store.Aircraft(ctx, icao)
		e = regEntry{info: info, expires: now.Add(registryTTL)}
		switch {
		case err != nil:
			metrics.RegistryLookupErr.Inc()
			e.expires = now.Add(negativeTTL)
		case !found:
			e.expires = now.Add(negativeTTL)
		}
		p.mu.Lock()
		p.registry[icao] = e
		p.mu.Unlock()
	}
	add := store.AircraftInfo{}
	need := false
	if e.info.Registration == nil && o.Registration != nil {
		add.Registration, need = o.Registration, true
	}
	if e.info.TypeCode == nil && o.TypeCode != nil {
		add.TypeCode, need = o.TypeCode, true
	}
	if e.info.Category == nil && o.Category != nil {
		add.Category, need = o.Category, true
	}
	if need {
		if changed, err := p.Store.CompleteAircraft(ctx, icao, add); err != nil {
			metrics.RegistryLookupErr.Inc()
		} else {
			if changed {
				metrics.RegistryUpserts.Inc()
			}
			e.info.Registration = coalesce(e.info.Registration, add.Registration)
			e.info.TypeCode = coalesce(e.info.TypeCode, add.TypeCode)
			e.info.Category = coalesce(e.info.Category, add.Category)
			p.mu.Lock()
			p.registry[icao] = e
			p.mu.Unlock()
		}
	}
	return e.info
}

func coalesce(a, b *string) *string {
	if a != nil {
		return a
	}
	return b
}

// Tick emits the 1 Hz grid, publishes it, writes it (plus anything pending from a database
// outage) and reports whether everything consumed so far is durable (safe to commit).
func (p *Pipeline) Tick(ctx context.Context) bool {
	start := time.Now()
	defer func() { metrics.TickSeconds.Observe(time.Since(start).Seconds()) }()
	p.tickMu.Lock()
	defer p.tickMu.Unlock()

	p.mu.Lock()
	out := p.tracker.Emit()
	if !p.dataNow.IsZero() {
		p.tracker.Sweep(p.dataNow)
	}
	metrics.Tracks.Set(float64(p.tracker.Len()))
	p.mu.Unlock()

	kept := out[:0]
	for _, f := range out {
		if !p.Blocked.Blocked(f.Icao24, nil) {
			kept = append(kept, f)
		}
	}
	if len(kept) > 0 {
		if err := p.Sink.Publish(ctx, kept); err != nil {
			metrics.PublishError.Inc()
			p.Log.Warn("positions.fused publish failed", "n", len(kept), "err", err)
		} else {
			metrics.Published.Add(float64(len(kept)))
		}
	}
	p.pending = append(p.pending, kept...)
	if over := len(p.pending) - p.MaxPending; over > 0 {
		metrics.PendingDrop.Add(float64(over))
		p.pending = append(p.pending[:0], p.pending[over:]...)
	}
	for len(p.pending) > 0 {
		chunk := p.pending[:min(writeChunk, len(p.pending))]
		wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		n, err := p.Store.InsertPositions(wctx, chunk)
		cancel()
		if err != nil {
			metrics.WriteErrors.Inc()
			metrics.Pending.Set(float64(len(p.pending)))
			p.Log.Error("aircraft_position write failed; keeping rows and offsets for retry", "pending", len(p.pending), "err", err)
			return false
		}
		metrics.Written.Add(float64(n))
		p.pending = p.pending[len(chunk):]
	}
	p.pending = nil
	metrics.Pending.Set(0)
	return true
}

// Run consumes until ctx ends, then flushes once more.
func (p *Pipeline) Run(ctx context.Context, src Source) error {
	next := p.Now().Truncate(time.Second).Add(time.Second)
	for {
		pctx, cancel := context.WithDeadline(ctx, next)
		vals, err := src.Poll(pctx)
		cancel()
		if err != nil && ctx.Err() == nil && pctx.Err() == nil {
			p.Log.Warn("positions.raw poll error", "err", err)
			if len(vals) == 0 {
				select { // broker down: do not spin
				case <-ctx.Done():
				case <-time.After(200 * time.Millisecond):
				}
			}
		}
		for _, v := range vals {
			p.Handle(ctx, v)
		}
		if ctx.Err() != nil {
			flush, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			if p.Tick(flush) {
				_ = src.Commit(flush)
			}
			cancel()
			return nil
		}
		if now := p.Now(); !now.Before(next) {
			if p.Tick(ctx) {
				if err := src.Commit(ctx); err != nil && ctx.Err() == nil {
					p.Log.Warn("offset commit failed", "err", err)
				}
			}
			next = now.Truncate(time.Second).Add(time.Second)
		}
	}
}
