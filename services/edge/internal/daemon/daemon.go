// Package daemon runs the edge daemon: one pipeline per feed, the uplink, the ADS-B poller,
// health frames, ring housekeeping, the systemd watchdog and the local metrics endpoint.
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/http"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/squelch/squelch/packages/edgekit/proto"
	"github.com/squelch/squelch/services/edge/internal/adsb"
	"github.com/squelch/squelch/services/edge/internal/config"
	"github.com/squelch/squelch/services/edge/internal/opus"
	"github.com/squelch/squelch/services/edge/internal/ring"
	"github.com/squelch/squelch/services/edge/internal/sdnotify"
	"github.com/squelch/squelch/services/edge/internal/squelch"
	"github.com/squelch/squelch/services/edge/internal/sysinfo"
	"github.com/squelch/squelch/services/edge/internal/uplink"
)

// Daemon is a running edge daemon.
type Daemon struct {
	cfg     *config.Config
	log     *slog.Logger
	version string
	ring    *ring.Ring
	up      *uplink.Uplink
	chans   []*channel
	byID    map[string]*channel
	started time.Time

	mu          sync.Mutex
	metricsAddr string
	clockMs     int64
	clockOK     bool
}

// New prepares the daemon: opens the ring buffer, restores uplink state and builds the feed
// pipelines. Nothing runs until Run.
func New(cfg *config.Config, log *slog.Logger, version string) (*Daemon, error) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	log = log.With("component", "edge", "receiver_id", cfg.ReceiverID)
	d := &Daemon{cfg: cfg, log: log, version: version, byID: map[string]*channel{}, started: time.Now()}
	r, err := ring.Open(ring.Options{Dir: filepath.Join(cfg.DataDir, "ring"), Retention: cfg.Retention(), MaxBytes: cfg.RingMaxMB << 20})
	if err != nil {
		return nil, err
	}
	d.ring = r
	tlsCfg, err := cfg.ClientTLS()
	if err != nil {
		r.Close()
		return nil, err
	}
	enc, err := proto.ParseEncoding(cfg.Encoding)
	if err != nil {
		r.Close()
		return nil, err
	}
	feeds := make([]proto.HelloFeed, len(cfg.Feeds))
	for i, f := range cfg.Feeds {
		feeds[i] = proto.HelloFeed{FeedID: f.ID, FrequencyKHz: f.FrequencyKHz}
	}
	d.up, err = uplink.New(uplink.Config{
		URL: cfg.EdgeURL(), TLS: tlsCfg, Encoding: enc, ReceiverID: cfg.ReceiverID,
		FWVersion: d.FWVersion(), ClockSource: cfg.ClockSource, Feeds: feeds,
		MinBackoff: time.Duration(cfg.Reconnect.MinMs) * time.Millisecond, MaxBackoff: time.Duration(cfg.Reconnect.MaxMs) * time.Millisecond,
		StatePath: filepath.Join(cfg.DataDir, "state.json"), Ring: r, Log: log.With("component", "uplink"),
		Health: d.health, ClockOffset: d.clockOffset, OnWelcome: d.welcome, OnCommand: d.command,
	})
	if err != nil {
		r.Close()
		return nil, err
	}
	for i, f := range cfg.Feeds {
		c, err := newChannel(f, cfg.FeedSquelch(i), cfg.MaxClockDriftMs, r, d.up, log)
		if err != nil {
			r.Close()
			return nil, fmt.Errorf("feed %s: %w", f.ID, err)
		}
		d.chans = append(d.chans, c)
		d.byID[f.ID] = c
	}
	return d, nil
}

// FWVersion is reported in hello.
func (d *Daemon) FWVersion() string {
	return fmt.Sprintf("squelch-edge/%s (%s)", d.version, opus.Version())
}

// Run blocks until ctx ends, then flushes state and closes the ring buffer.
func (d *Daemon) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	srv, err := d.serveMetrics()
	if err != nil {
		return err
	}
	defer srv.Close()

	var wg sync.WaitGroup
	start := func(f func()) {
		wg.Add(1)
		go func() { defer wg.Done(); f() }()
	}
	for _, c := range d.chans {
		start(func() { c.run(ctx) })
	}
	start(func() { d.up.Run(ctx) })
	if d.cfg.ADSB != nil {
		start(func() { adsb.Run(ctx, *d.cfg.ADSB, d.log.With("component", "adsb"), d.up.ADSB) })
	}
	start(func() { d.clockLoop(ctx) })
	_ = sdnotify.Ready()
	_ = sdnotify.Status(fmt.Sprintf("%d feeds", len(d.chans)))
	d.log.Info("edge daemon started", "version", d.FWVersion(), "feeds", len(d.chans), "ingest", d.cfg.IngestURL, "metrics", d.MetricsAddr())

	d.housekeeping(ctx)

	_ = sdnotify.Stopping()
	wg.Wait()
	errs := []error{d.ring.Flush(), d.up.SaveState(), d.ring.Close()}
	d.log.Info("edge daemon stopped")
	return errors.Join(errs...)
}

// housekeeping flushes the ring and state every second, prunes every minute and pings the
// systemd watchdog while the pipelines are alive.
func (d *Daemon) housekeeping(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	wd, wdOn := sdnotify.WatchdogInterval()
	lastPing, lastPrune := time.Time{}, time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			if err := d.ring.Flush(); err != nil {
				d.log.Error("ring flush", "err", err)
			}
			if err := d.up.SaveState(); err != nil {
				d.log.Error("save state", "err", err)
			}
			if now.Sub(lastPrune) >= time.Minute {
				lastPrune = now
				if n, err := d.ring.Prune(now.UnixMilli()); err != nil || n > 0 {
					d.log.Info("ring pruned", "segments", n, "err", err)
				}
			}
			if wdOn && now.Sub(lastPing) >= wd/2 && d.Healthy() {
				_ = sdnotify.Watchdog()
				lastPing = now
			}
		}
	}
}

// Healthy reports whether every feed pipeline produced a frame or (re)started its input in the
// last minute. A wedged pipeline stops the watchdog pings and systemd restarts the daemon.
func (d *Daemon) Healthy() bool {
	cutoff := time.Now().Add(-time.Minute).UnixMilli()
	for _, c := range d.chans {
		if c.lastLoop.Load() < cutoff {
			return false
		}
	}
	return true
}

func (d *Daemon) clockLoop(ctx context.Context) {
	for {
		ms, ok := sysinfo.ChronyOffsetMs(ctx)
		d.mu.Lock()
		d.clockMs, d.clockOK = ms, ok
		d.mu.Unlock()
		if ok && abs(ms) > 500 {
			d.log.Warn("clock offset over 500 ms", "offset_ms", ms)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(30 * time.Second):
		}
	}
}

func (d *Daemon) clockOffset() (int64, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.clockMs, d.clockOK
}

func (d *Daemon) health() proto.Health {
	h := proto.Health{CPUTempC: sysinfo.CPUTempC(), DiskFreeMB: sysinfo.DiskFreeMB(d.cfg.DataDir), UptimeS: int64(time.Since(d.started).Seconds())}
	for _, c := range d.chans {
		st := c.sq.TakeInterval()
		h.Feeds = append(h.Feeds, proto.HealthFeed{
			FeedID: c.feed.ID, SNRDB: round1(st.SNRDB), SquelchDuty: math.Round(st.Duty*1000) / 1000,
			NoiseFloorDBFS: round1(st.NoiseFloorDBFS), StuckSquelch: st.Stuck, SquelchOffsetDB: st.OffsetDB,
		})
	}
	return h
}

// welcome applies per-feed squelch settings from the cloud.
func (d *Daemon) welcome(w proto.Welcome) {
	for _, fs := range w.Config.Feeds {
		c := d.byID[fs.FeedID]
		if c == nil {
			continue
		}
		d.setSquelch(c, fs.OpenAboveNoiseDB, fs.CloseAboveNoiseDB, fs.HangMs)
	}
}

func (d *Daemon) setSquelch(c *channel, open, close float64, hangMs int) {
	p := c.sq.Params().Merge(&config.Squelch{OpenAboveNoiseDB: open, CloseAboveNoiseDB: close, HangMs: hangMs})
	if p.CloseAboveNoiseDB <= 0 || p.OpenAboveNoiseDB <= p.CloseAboveNoiseDB || p.HangMs < 0 || p.HangMs > 5000 {
		d.log.Warn("ignoring invalid squelch settings", "feed_id", c.feed.ID, "open", open, "close", close, "hang_ms", hangMs)
		return
	}
	c.sq.SetParams(p)
	d.log.Info("squelch updated", "feed_id", c.feed.ID, "open_above_noise_db", p.OpenAboveNoiseDB, "close_above_noise_db", p.CloseAboveNoiseDB, "hang_ms", p.HangMs)
}

// command handles cloud commands.
func (d *Daemon) command(cmd proto.Command) {
	log := d.log.With("command", cmd.Name, "feed_id", cmd.FeedID)
	c := d.byID[cmd.FeedID]
	needFeed := func() bool {
		if c == nil {
			log.Warn("command for unknown feed")
		}
		return c != nil
	}
	switch cmd.Name {
	case proto.CommandResquelch:
		if needFeed() && !c.do(func() { c.sq.Force(c.lastTs+squelch.FrameMs, proto.CloseCommand, c.handle) }) {
			log.Warn("command queue full")
		}
	case proto.CommandRestartFeed:
		if needFeed() {
			select {
			case c.restart <- struct{}{}:
			default:
			}
		}
	case proto.CommandSetSquelch:
		if needFeed() {
			d.setSquelch(c, num(cmd.Args["open_above_noise_db"]), num(cmd.Args["close_above_noise_db"]), int(num(cmd.Args["hang_ms"])))
		}
	case proto.CommandReboot:
		if !d.cfg.AllowReboot {
			log.Warn("reboot command ignored (allow_reboot is false)")
			return
		}
		log.Warn("rebooting on cloud command")
		go func() { _ = exec.Command("systemctl", "reboot").Run() }()
	default:
		log.Warn("unknown command")
	}
	log.Info("command handled")
}

func num(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case int64:
		return float64(x)
	case uint64:
		return float64(x)
	case int:
		return float64(x)
	}
	return 0
}

// ---- introspection

// FeedSnapshot is one feed's state.
type FeedSnapshot struct {
	ID            string           `json:"id"`
	Label         string           `json:"label"`
	Squelch       squelch.Stats    `json:"squelch"`
	FramesIn      uint64           `json:"frames_in"`
	FramesEncoded uint64           `json:"frames_encoded"`
	InputRestarts uint64           `json:"input_restarts"`
	RingErrors    uint64           `json:"ring_errors"`
	LastFrameAgeS float64          `json:"last_frame_age_s"`
	AnchorMs      int64            `json:"anchor_ms"`
	RingBytes     int64            `json:"ring_bytes"`
	CarrierCount  int              `json:"carrier_count"`
	Carriers      []CarrierRecord  `json:"carriers"`
	Uplink        uplink.FeedStats `json:"uplink"`
}

// Snapshot is the daemon's state (metrics, /debug/snapshot, tests).
type Snapshot struct {
	Version string         `json:"version"`
	UptimeS float64        `json:"uptime_s"`
	Healthy bool           `json:"healthy"`
	Uplink  uplink.Stats   `json:"uplink"`
	Feeds   []FeedSnapshot `json:"feeds"`
}

// Snapshot returns the current state.
func (d *Daemon) Snapshot() Snapshot {
	up := d.up.Stats()
	s := Snapshot{Version: d.FWVersion(), UptimeS: time.Since(d.started).Seconds(), Healthy: d.Healthy(), Uplink: up}
	now := time.Now().UnixMilli()
	for _, c := range d.chans {
		c.mu.Lock()
		carriers := append([]CarrierRecord(nil), c.carriers...)
		total := c.total
		c.mu.Unlock()
		age := -1.0
		if t := c.lastFrame.Load(); t > 0 {
			age = float64(now-t) / 1000
		}
		s.Feeds = append(s.Feeds, FeedSnapshot{
			ID: c.feed.ID, Label: c.feed.Label, Squelch: c.sq.Stats(), FramesIn: c.framesIn.Load(), FramesEncoded: c.framesEncoded.Load(),
			InputRestarts: c.restarts.Load(), RingErrors: c.ringErrors.Load(), LastFrameAgeS: age, AnchorMs: c.anchor.Load(),
			RingBytes: d.ring.Bytes(c.feed.ID), CarrierCount: total, Carriers: carriers, Uplink: up.Feeds[c.feed.ID],
		})
	}
	return s
}

// Ring exposes the ring buffer (tests compare it with what the cloud received).
func (d *Daemon) Ring() *ring.Ring { return d.ring }

// MetricsAddr is the bound metrics address once Run has started.
func (d *Daemon) MetricsAddr() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.metricsAddr
}

func (d *Daemon) serveMetrics() (*http.Server, error) {
	ln, err := net.Listen("tcp", d.cfg.MetricsAddr)
	if err != nil {
		return nil, fmt.Errorf("metrics: %w", err)
	}
	d.mu.Lock()
	d.metricsAddr = ln.Addr().String()
	d.mu.Unlock()
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", metricsHandler(d))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		if !d.Healthy() {
			http.Error(w, "feed pipeline stalled", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		if !d.up.Connected() {
			http.Error(w, "not connected to ingest", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /debug/snapshot", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(d.Snapshot())
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	return srv, nil
}
