package daemon

import (
	"testing"

	"github.com/squelch/squelch/packages/edgekit/proto"
	"github.com/squelch/squelch/services/edge/internal/config"
)

const feedID = "0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b"

// newTestDaemon builds a daemon without running it (no network, no inputs).
func newTestDaemon(t *testing.T) *Daemon {
	t.Helper()
	cfg := &config.Config{
		Site: "ksfo-sim-01", IngestURL: "wss://127.0.0.1:1/v1/edge", TLS: config.TLS{DevPKI: true},
		DataDir: t.TempDir(), MetricsAddr: "127.0.0.1:0",
		Feeds: []config.Feed{{ID: feedID, Label: "SFO Tower", FrequencyKHz: 120500,
			Input: config.Input{Kind: config.InputTCP, Addr: "127.0.0.1:1"}}},
	}
	cfg.Defaults()
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	d, err := New(cfg, nil, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.ring.Close() })
	return d
}

func TestWelcomeAndSetSquelch(t *testing.T) {
	d := newTestDaemon(t)
	c := d.byID[feedID]

	// Welcome overrides apply per feed; unknown feeds are ignored.
	d.welcome(proto.Welcome{Config: proto.WelcomeConfig{Feeds: []proto.FeedSquelch{
		{FeedID: feedID, OpenAboveNoiseDB: 10, CloseAboveNoiseDB: 6, HangMs: 400},
		{FeedID: "30000000-0000-7000-8000-000000000099", OpenAboveNoiseDB: 1},
	}}})
	if p := c.sq.Params(); p.OpenAboveNoiseDB != 10 || p.CloseAboveNoiseDB != 6 || p.HangMs != 400 {
		t.Fatalf("welcome not applied: %+v", p)
	}

	// Invalid settings (open must exceed close) are rejected whole.
	d.command(proto.Command{Name: proto.CommandSetSquelch, FeedID: feedID, Args: map[string]any{"open_above_noise_db": 4.0}})
	if p := c.sq.Params(); p.OpenAboveNoiseDB != 10 {
		t.Fatalf("invalid set_squelch applied: %+v", p)
	}

	// Partial updates keep the other fields; CBOR integers decode as uint64.
	d.command(proto.Command{Name: proto.CommandSetSquelch, FeedID: feedID, Args: map[string]any{"hang_ms": uint64(250), "open_above_noise_db": 12.5}})
	if p := c.sq.Params(); p.OpenAboveNoiseDB != 12.5 || p.CloseAboveNoiseDB != 6 || p.HangMs != 250 {
		t.Fatalf("set_squelch: %+v", p)
	}
}

func TestCommandsNeverBlock(t *testing.T) {
	d := newTestDaemon(t)
	c := d.byID[feedID]
	for range 100 { // nothing drains the queues: commands must drop, not block the uplink
		d.command(proto.Command{Name: proto.CommandRestartFeed, FeedID: feedID})
		d.command(proto.Command{Name: proto.CommandResquelch, FeedID: feedID})
	}
	if len(c.restart) != 1 {
		t.Fatalf("restart queue %d", len(c.restart))
	}
	d.command(proto.Command{Name: proto.CommandResquelch, FeedID: "30000000-0000-7000-8000-000000000099"})
	d.command(proto.Command{Name: proto.CommandReboot}) // allow_reboot is false: ignored
	d.command(proto.Command{Name: "format_disk"})
}

func TestSnapshotAndHealth(t *testing.T) {
	d := newTestDaemon(t)
	s := d.Snapshot()
	if len(s.Feeds) != 1 || s.Feeds[0].ID != feedID || s.Feeds[0].LastFrameAgeS != -1 {
		t.Fatalf("snapshot %+v", s)
	}
	h := d.health()
	if len(h.Feeds) != 1 || h.Feeds[0].FeedID != feedID || h.Feeds[0].SquelchDuty != 0 {
		t.Fatalf("health %+v", h)
	}
	if d.Healthy() {
		t.Fatal("a daemon whose pipelines never ran is not healthy")
	}
}
