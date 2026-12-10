package uplink

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/squelch/squelch/packages/edgekit/backfill"
	"github.com/squelch/squelch/packages/edgekit/devpki"
	"github.com/squelch/squelch/packages/edgekit/proto"
	"github.com/squelch/squelch/packages/edgekit/sink"
	"github.com/squelch/squelch/services/edge/internal/netcut"
	"github.com/squelch/squelch/services/edge/internal/ring"
)

const feed = "0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b"

type rig struct {
	t    *testing.T
	sink *sink.Server
	ring *ring.Ring
	up   *Uplink
	seq  uint32
	dir  string
}

func newRig(t *testing.T, url string, dir string) *rig {
	t.Helper()
	r, err := ring.Open(ring.Options{Dir: filepath.Join(dir, "ring")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	tlsCfg := devpki.ClientTLS("ksfo-sim-01")
	tlsCfg.ServerName = "localhost"
	up, err := New(Config{
		URL: url, TLS: tlsCfg, Encoding: proto.CBOR, ReceiverID: "20000000-0000-7000-8000-000000000001",
		FWVersion: "test", ClockSource: "ntp", Feeds: []proto.HelloFeed{{FeedID: feed, FrequencyKHz: 120500}},
		MinBackoff: 20 * time.Millisecond, MaxBackoff: 200 * time.Millisecond, StatePath: filepath.Join(dir, "state.json"),
		Ring: r, HealthInterval: 100 * time.Millisecond, PingInterval: 300 * time.Millisecond,
		Health: func() proto.Health { return proto.Health{Feeds: []proto.HealthFeed{{FeedID: feed}}} },
		Log:    nil,
	})
	if err != nil {
		t.Fatal(err)
	}
	return &rig{t: t, ring: r, up: up, dir: dir}
}

// frames encodes n frames from startMs (stored in the ring, then handed to the uplink).
func (g *rig) frames(startMs int64, n int) {
	g.t.Helper()
	for i := 0; i < n; i++ {
		f := backfill.Frame{Seq: g.seq, StartMs: startMs + int64(i)*20, Opus: []byte{0xf8, byte(g.seq), byte(g.seq >> 8)}}
		g.seq++
		if err := g.ring.Append(feed, f); err != nil {
			g.t.Fatal(err)
		}
		g.up.Audio(feed, f)
	}
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func startSink(t *testing.T) *sink.Server {
	t.Helper()
	s, err := sink.Start(sink.Config{AckInterval: 50 * time.Millisecond, AllowedFingerprints: map[string]string{
		devpki.Receiver("ksfo-sim-01").Fingerprint(): "20000000-0000-7000-8000-000000000001",
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// checkExact: the cloud holds every frame the edge encoded exactly once (live or backfill).
func checkExact(t *testing.T, s *sink.Server, total int) (live, filled int) {
	t.Helper()
	rep := s.Report()
	if v := rep.Violations(); len(v) > 0 {
		t.Fatalf("protocol violations: %v", v)
	}
	l, f := rep.FeedFrames(feed)
	for seq := uint32(0); seq < uint32(total); seq++ {
		_, inL := l[seq]
		_, inF := f[seq]
		if inL == inF {
			t.Fatalf("seq %d: live=%v backfill=%v (want exactly one)", seq, inL, inF)
		}
	}
	if len(l)+len(f) != total {
		t.Fatalf("cloud holds %d frames, edge encoded %d", len(l)+len(f), total)
	}
	return len(l), len(f)
}

func TestLiveSession(t *testing.T) {
	s := startSink(t)
	g := newRig(t, s.URL()+"?enc=cbor", t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go g.up.Run(ctx)
	eventually(t, "connect", g.up.Connected)

	t0 := time.Now().UnixMilli()
	g.up.Open(feed, t0, -20, "4bf92f3577b34da6a3ce929d0e0e4736")
	g.frames(t0, 100)
	g.up.Close(feed, t0+2000, proto.CloseSquelch)
	g.up.ADSB([]proto.ADSBMessage{{Icao24: "a4c2f1", TsMs: t0, Lat: 37.6, Lon: -122.3}})
	eventually(t, "ack", func() bool { return g.up.Stats().Feeds[feed].AckedThroughMs == t0+2000 })
	eventually(t, "adsb and health", func() bool {
		r := s.Report()
		return len(r.Aircraft()) == 1 && r.Sessions[0].Frames["health"] >= 2
	})
	checkExact(t, s, 100)
	fs := s.Report().Feed(feed)
	if len(fs.Transmissions) != 1 || fs.TraceIDs != 1 || fs.Transmissions[0].Frames != 100 {
		t.Fatalf("feed %+v", fs)
	}
	if p := g.up.Pending(feed); len(p) != 0 {
		t.Fatalf("pending after a clean session: %v", p)
	}
}

func TestNetworkCutBackfillsExactlyTheMissingFrames(t *testing.T) {
	s := startSink(t)
	proxy, err := netcut.Start(s.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	g := newRig(t, fmt.Sprintf("wss://%s/v1/edge?enc=cbor", proxy.Addr()), t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go g.up.Run(ctx)
	eventually(t, "connect", g.up.Connected)

	t0 := time.Now().UnixMilli()
	g.up.Open(feed, t0, -20, "")
	g.frames(t0, 100)
	g.up.Close(feed, t0+2000, proto.CloseSquelch)
	eventually(t, "first transmission closed at the cloud", func() bool { return len(s.Report().Feed(feed).Transmissions) == 1 })
	g.up.Open(feed, t0+3000, -20, "")
	g.frames(t0+3000, 20) // live but cut before any ack can arrive: the cloud may or may not have these
	proxy.Cut()
	eventually(t, "disconnect", func() bool { return !g.up.Connected() })

	g.up.Close(feed, t0+3400, proto.CloseSquelch)
	g.up.Open(feed, t0+5000, -20, "") // a whole transmission while offline
	g.frames(t0+5000, 100)
	g.up.Close(feed, t0+7000, proto.CloseSquelch)
	g.up.Open(feed, t0+9000, -20, "") // a transmission that starts offline ...
	g.frames(t0+9000, 50)
	proxy.Restore()
	eventually(t, "reconnect", g.up.Connected)
	g.frames(t0+10000, 50) // ... and continues live: carrier_open is re-sent first
	g.up.Close(feed, t0+11000, proto.CloseSquelch)

	eventually(t, "backfill settled", func() bool {
		st := g.up.Stats()
		return len(g.up.Pending(feed)) == 0 && st.Feeds[feed].AckedThroughMs == t0+11000
	})
	live, filled := checkExact(t, s, 320)
	if filled < 150 {
		t.Fatalf("backfill carried %d frames; the 150 encoded offline must be among them", filled)
	}
	rep := s.Report()
	for _, b := range rep.Backfills {
		if !b.Verified {
			t.Fatalf("backfill not verified: %+v", b)
		}
	}
	if n := len(rep.Feed(feed).Transmissions); n != 2 {
		t.Fatalf("%d live transmissions, want 2 (before the cut, and the one resumed after it)", n)
	}
	t.Logf("live %d, backfilled %d, uploads %d, sessions %d", live, filled, len(rep.Backfills), len(rep.Sessions))
}

func TestPendingSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	// First run: ingest unreachable; frames pile up as pending and are persisted.
	g := newRig(t, "wss://127.0.0.1:1/v1/edge?enc=cbor", dir)
	ctx, cancel := context.WithCancel(context.Background())
	go g.up.Run(ctx)
	t0 := time.Now().UnixMilli()
	g.up.Open(feed, t0, -20, "")
	g.frames(t0, 40)
	g.up.Close(feed, t0+800, proto.CloseSquelch)
	cancel()
	if err := g.up.SaveState(); err != nil {
		t.Fatal(err)
	}
	g.ring.Close()

	// Second run: same data dir, ingest reachable.
	s := startSink(t)
	g2 := newRig(t, s.URL()+"?enc=cbor", dir)
	if p := g2.up.Pending(feed); len(p) != 1 || p[0] != (backfill.Range{From: t0, To: t0 + 800}) {
		t.Fatalf("restored pending %v", p)
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	go g2.up.Run(ctx2)
	eventually(t, "backfill after restart", func() bool { return len(g2.up.Pending(feed)) == 0 && g2.up.Stats().Feeds[feed].BackfillFrames == 40 })
	if _, filled := checkExact(t, s, 40); filled != 40 {
		t.Fatalf("backfilled %d", filled)
	}
}

func TestBackoffBounds(t *testing.T) {
	for attempt := 0; attempt < 40; attempt++ {
		d := backoff(time.Second, time.Minute, attempt)
		if d < time.Second || d > time.Minute {
			t.Fatalf("attempt %d: %v", attempt, d)
		}
	}
	if backoff(time.Second, time.Minute, 0) != time.Second {
		t.Fatal("first retry is the minimum")
	}
}
