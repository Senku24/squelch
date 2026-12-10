package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	contracts "github.com/squelch/squelch/packages/contracts/go"
	"github.com/squelch/squelch/services/fusion/internal/blocklist"
	"github.com/squelch/squelch/services/fusion/internal/store"
	"github.com/squelch/squelch/services/fusion/internal/track"
)

type memStore struct {
	mu       sync.Mutex
	rows     map[string][]track.Fused
	fail     bool
	registry map[string]store.AircraftInfo
	complete []string
}

func newMemStore() *memStore {
	return &memStore{rows: map[string][]track.Fused{}, registry: map[string]store.AircraftInfo{}}
}

func (m *memStore) InsertPositions(_ context.Context, rows []track.Fused) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return 0, errors.New("db down")
	}
	for _, r := range rows {
		m.rows[r.Icao24] = append(m.rows[r.Icao24], r)
	}
	return int64(len(rows)), nil
}

func (m *memStore) Aircraft(_ context.Context, icao string) (store.AircraftInfo, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.registry[icao]
	return a, ok, nil
}

func (m *memStore) CompleteAircraft(_ context.Context, icao string, a store.AircraftInfo) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.complete = append(m.complete, icao)
	m.registry[icao] = a
	return true, nil
}

func (m *memStore) count(icao string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.rows[icao])
}

type memSink struct {
	mu   sync.Mutex
	rows []track.Fused
}

func (s *memSink) Publish(_ context.Context, rows []track.Fused) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rows = append(s.rows, rows...)
	return nil
}

func (s *memSink) has(icao string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.rows {
		if r.Icao24 == icao {
			return true
		}
	}
	return false
}

func p[T any](v T) *T { return &v }

func raw(icao string, ts time.Time, src string, reg *string) []byte {
	b, _ := json.Marshal(contracts.TopicPositionRaw{
		SchemaVersion: 1, Icao24: icao, Ts: ts, Lat: 37.6, Lon: -122.3, AltFt: p(3000), GsKt: p(150.0),
		TrackDeg: p(90.0), Source: src, Registration: reg, Callsign: p("TST1"),
	})
	return b
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func setup(t *testing.T) (*Pipeline, *memStore, *memSink, *blocklist.List, *clock) {
	t.Helper()
	st, sink := newMemStore(), &memSink{}
	bl := &blocklist.List{}
	bl.Replace(map[string]bool{"a81c3e": true}, map[string]bool{"N617XY": true})
	c := &clock{t: time.Date(2026, 12, 11, 16, 0, 0, 0, time.UTC)}
	pl := New(track.New(nil), st, sink, bl, slog.New(slog.DiscardHandler))
	pl.Now = c.now
	return pl, st, sink, bl, c
}

func TestBlockedNeverStoredOrPublished(t *testing.T) {
	pl, st, sink, _, c := setup(t)
	ctx := context.Background()
	for s := range 5 {
		ts := c.t.Add(time.Duration(s) * time.Second)
		pl.Handle(ctx, raw("a4c2f1", ts, track.SourceOwn, nil))
		pl.Handle(ctx, raw("a81c3e", ts, track.SourceOwn, nil))             // blocked by icao24
		pl.Handle(ctx, raw("abcdef", ts, track.SourceADSBLol, p("n617xy"))) // blocked by registration
		if !pl.Tick(ctx) {
			t.Fatal("tick not durable")
		}
	}
	if got := st.count("a4c2f1"); got != 5 {
		t.Fatalf("a4c2f1 rows %d, want 5 (1 Hz)", got)
	}
	if st.count("a81c3e") != 0 || st.count("abcdef") != 0 || sink.has("a81c3e") || sink.has("abcdef") {
		t.Fatal("blocked aircraft reached storage or positions.fused")
	}
	if !sink.has("a4c2f1") {
		t.Fatal("normal aircraft not published")
	}
}

func TestBlockListChangeAfterIngest(t *testing.T) {
	pl, st, sink, bl, c := setup(t)
	ctx := context.Background()
	pl.Handle(ctx, raw("a9e3b2", c.t, track.SourceOwn, nil))
	// The owner's request lands between the fix and the tick.
	bl.Replace(map[string]bool{"a81c3e": true, "a9e3b2": true}, nil)
	pl.Tick(ctx)
	if st.count("a9e3b2") != 0 || sink.has("a9e3b2") {
		t.Fatal("newly blocked aircraft emitted")
	}
	pl.Purge([]string{"a9e3b2"})
	pl.mu.Lock()
	n := pl.tracker.Len()
	pl.mu.Unlock()
	if n != 0 {
		t.Fatal("purged track kept")
	}
}

func TestDatabaseOutageKeepsRowsAndOffsets(t *testing.T) {
	pl, st, sink, _, c := setup(t)
	ctx := context.Background()
	st.fail = true
	for s := range 3 {
		pl.Handle(ctx, raw("a1f07c", c.t.Add(time.Duration(s)*time.Second), track.SourceOwn, nil))
		if pl.Tick(ctx) {
			t.Fatal("tick reported durable while the database is down")
		}
	}
	if !sink.has("a1f07c") {
		t.Fatal("live map must not wait for the database")
	}
	st.fail = false
	if !pl.Tick(ctx) || st.count("a1f07c") != 3 {
		t.Fatalf("after recovery: %d rows", st.count("a1f07c"))
	}
}

func TestPendingBufferIsBounded(t *testing.T) {
	pl, st, _, _, c := setup(t)
	ctx := context.Background()
	pl.MaxPending = 2
	st.fail = true
	for s := range 4 {
		pl.Handle(ctx, raw("a1f07c", c.t.Add(time.Duration(s)*time.Second), track.SourceOwn, nil))
		pl.Tick(ctx)
	}
	st.fail = false
	pl.Tick(ctx)
	if got := st.count("a1f07c"); got != 2 {
		t.Fatalf("rows after bounded outage %d, want 2 (oldest dropped)", got)
	}
}

func TestInvalidAndFutureDropped(t *testing.T) {
	pl, st, _, _, c := setup(t)
	ctx := context.Background()
	pl.Handle(ctx, []byte("not json"))
	pl.Handle(ctx, raw("XYZ123", c.t, track.SourceOwn, nil))
	pl.Handle(ctx, raw("a4c2f1", c.t, "opensky", nil))
	pl.Handle(ctx, raw("a4c2f1", c.t.Add(time.Hour), track.SourceOwn, nil))
	pl.Tick(ctx)
	if len(st.rows) != 0 {
		t.Fatalf("stored %v", st.rows)
	}
}

func TestRegistry(t *testing.T) {
	pl, st, sink, _, c := setup(t)
	ctx := context.Background()
	st.registry["a4c2f1"] = store.AircraftInfo{TypeCode: p("B738"), Category: p("A3")}
	pl.Handle(ctx, raw("a4c2f1", c.t, track.SourceOwn, nil))
	b, _ := json.Marshal(contracts.TopicPositionRaw{SchemaVersion: 1, Icao24: "a0b1c2", Ts: c.t, Lat: 37.6, Lon: -122.3,
		Source: track.SourceADSBLol, Registration: p("N801SM"), TypeCode: p("C25B"), Category: p("A2")})
	pl.Handle(ctx, b)
	pl.Tick(ctx)
	byIcao := map[string]track.Fused{}
	for _, r := range sink.rows {
		byIcao[r.Icao24] = r
	}
	if f := byIcao["a4c2f1"]; f.TypeCode == nil || *f.TypeCode != "B738" || *f.Category != "A3" {
		t.Fatalf("registry type not applied: %+v", f)
	}
	if len(st.complete) != 1 || st.complete[0] != "a0b1c2" || *st.registry["a0b1c2"].Registration != "N801SM" {
		t.Fatalf("registry not completed from adsb.lol: %v", st.complete)
	}
	// Cached: a second fix does not write the registry again.
	pl.Handle(ctx, raw("a0b1c2", c.t.Add(time.Second), track.SourceADSBLol, p("N801SM")))
	if len(st.complete) != 1 {
		t.Fatalf("registry written again: %v", st.complete)
	}
}

type memSource struct {
	mu        sync.Mutex
	batches   [][][]byte
	commits   int
	committed int // values handed out at the last commit
	handed    int
}

func (s *memSource) Poll(ctx context.Context) ([][]byte, error) {
	s.mu.Lock()
	if len(s.batches) > 0 {
		b := s.batches[0]
		s.batches = s.batches[1:]
		s.handed += len(b)
		s.mu.Unlock()
		return b, nil
	}
	s.mu.Unlock()
	<-ctx.Done()
	return nil, ctx.Err()
}

func (s *memSource) Commit(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.commits++
	s.committed = s.handed
	return nil
}

func TestRunCommitsOnlyDurableBatches(t *testing.T) {
	pl, st, _, _, _ := setup(t)
	pl.Now = time.Now
	now := time.Now().UTC()
	src := &memSource{batches: [][][]byte{{raw("a4c2f1", now, track.SourceOwn, nil), raw("a4c2f1", now.Add(time.Second), track.SourceOwn, nil)}}}
	st.mu.Lock()
	st.fail = true
	st.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = pl.Run(ctx, src); close(done) }()
	time.Sleep(2500 * time.Millisecond)
	src.mu.Lock()
	commits := src.commits
	src.mu.Unlock()
	if commits != 0 {
		t.Fatalf("committed %d times while writes failed", commits)
	}
	st.mu.Lock()
	st.fail = false
	st.mu.Unlock()
	time.Sleep(1500 * time.Millisecond)
	cancel()
	<-done
	src.mu.Lock()
	defer src.mu.Unlock()
	if src.commits == 0 || src.committed != 2 || st.count("a4c2f1") != 2 {
		t.Fatalf("commits %d committed %d rows %d", src.commits, src.committed, st.count("a4c2f1"))
	}
}
