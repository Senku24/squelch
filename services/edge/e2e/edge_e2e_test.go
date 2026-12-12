// Package e2e runs the edge daemon end to end (WP4 acceptance): the simulator stands in for the
// radios (raw PCM over TCP + readsb JSON), the reference sink stands in for ingest, and a TCP
// proxy between them cuts the network on demand. Nothing needs real radio hardware.
//
// Scenario time runs at --speed (default 10x). The daemon stamps audio by sample count, so its
// timestamps are scenario time from its anchor, and the simulator writes ground truth on the same
// clock.
package e2e

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/squelch/squelch/packages/edgekit/devpki"
	"github.com/squelch/squelch/packages/edgekit/proto"
	"github.com/squelch/squelch/packages/edgekit/sink"
	"github.com/squelch/squelch/services/edge/internal/config"
	"github.com/squelch/squelch/services/edge/internal/daemon"
	"github.com/squelch/squelch/services/edge/internal/netcut"
)

var (
	simBin    string // built simulator
	skipWhy   string
	speed     = envFloat("SQUELCH_EDGE_E2E_SPEED", 10)
	tts       = envOr("SQUELCH_SIM_TTS", "auto")
	scenarios = mustAbs("../../../tools/simulator/scenarios")
)

var addrRe = regexp.MustCompile(`(?:tcp|http)://([0-9.]+:[0-9]+)`)

const receiverID = "20000000-0000-7000-8000-000000000001" // ksfo-sim-01

func TestMain(m *testing.M) {
	os.Exit(func() int {
		if os.Getenv("SQUELCH_EDGE_E2E") == "0" {
			skipWhy = "SQUELCH_EDGE_E2E=0"
			return m.Run()
		}
		if _, err := exec.LookPath("ffmpeg"); err != nil {
			skipWhy = "ffmpeg not installed (the simulator renders audio with it)"
			return m.Run()
		}
		dir, err := os.MkdirTemp("", "squelch-edge-e2e")
		if err != nil {
			panic(err)
		}
		defer os.RemoveAll(dir)
		simBin = filepath.Join(dir, "simulator")
		build := exec.Command("go", "build", "-o", simBin, ".")
		build.Dir = mustAbs("../../../tools/simulator")
		if out, err := build.CombinedOutput(); err != nil {
			fmt.Fprintf(os.Stderr, "build simulator: %v\n%s", err, out)
			return 1
		}
		// Render once up front so parallel runs only read the cache.
		render := exec.Command(simBin, "render", "--tts", tts,
			filepath.Join(scenarios, "normal_tower.yaml"), filepath.Join(scenarios, "stuck_squelch.yaml"))
		if out, err := render.CombinedOutput(); err != nil {
			fmt.Fprintf(os.Stderr, "render scenarios: %v\n%s", err, out)
			return 1
		}
		return m.Run()
	}())
}

// ---- rig

type truth struct {
	FeedID  string `json:"feed_id"`
	StartMs int64  `json:"start_ms"`
	EndMs   int64  `json:"end_ms"`
	Speaker string `json:"speaker_role"`
}

type scenarioFile struct {
	Feeds []struct {
		ID           string `yaml:"id"`
		Label        string `yaml:"label"`
		FrequencyKHz int    `yaml:"frequency_khz"`
	} `yaml:"feeds"`
	Aircraft []struct {
		Icao24 string `yaml:"icao24"`
	} `yaml:"aircraft"`
}

type rig struct {
	t      *testing.T
	sc     scenarioFile
	sink   *sink.Server
	proxy  *netcut.Proxy
	d      *daemon.Daemon
	simErr chan error
	dDone  chan error
	truthF string
	truth  []truth
}

func start(t *testing.T, name string) *rig {
	t.Helper()
	if skipWhy != "" {
		t.Skip(skipWhy)
	}
	if testing.Short() {
		t.Skip("edge e2e runs full scenarios; skipped with -short")
	}
	g := &rig{t: t, simErr: make(chan error, 1), dDone: make(chan error, 1)}
	path := filepath.Join(scenarios, name+".yaml")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(b, &g.sc); err != nil {
		t.Fatal(err)
	}

	g.sink, err = sink.Start(sink.Config{AckInterval: 200 * time.Millisecond, AllowedFingerprints: map[string]string{
		devpki.Receiver("ksfo-sim-01").Fingerprint(): receiverID,
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { g.sink.Close() })
	g.proxy, err = netcut.Start(g.sink.Addr())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { g.proxy.Close() })

	// Simulator: each feed's PCM and readsb JSON on free ports (read back from its log); the
	// scenario clock starts when the daemon has connected to every feed.
	g.truthF = filepath.Join(t.TempDir(), "truth.jsonl")
	ctx, cancel := context.WithCancel(context.Background())
	sim := exec.CommandContext(ctx, simBin, "raw", "--tts", tts, "--speed", fmt.Sprint(speed), "--wait-clients",
		"--truth", g.truthF, "--pcm", "127.0.0.1:0", "--adsb", "127.0.0.1:0", path)
	stderr, err := sim.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := sim.Start(); err != nil {
		t.Fatal(err)
	}
	var pcmAddrs []string
	var adsbAddr string
	waiting := make(chan struct{})
	go func() {
		sc := bufio.NewScanner(stderr)
		once := false
		for sc.Scan() {
			line := sc.Text()
			switch {
			case once:
			case strings.Contains(line, "pcm s16le"):
				pcmAddrs = append(pcmAddrs, addrRe.FindStringSubmatch(line)[1])
			case strings.Contains(line, "ADS-B readsb JSON"):
				adsbAddr = addrRe.FindStringSubmatch(line)[1]
			case strings.Contains(line, "waiting for a client"):
				once = true
				close(waiting)
			}
		}
	}()
	go func() { g.simErr <- sim.Wait() }()
	select {
	case <-waiting:
	case err := <-g.simErr:
		cancel()
		t.Fatalf("simulator exited early: %v", err)
	case <-time.After(60 * time.Second):
		cancel()
		t.Fatal("simulator did not start")
	}
	if len(pcmAddrs) != len(g.sc.Feeds) || adsbAddr == "" {
		cancel()
		t.Fatalf("simulator addresses: pcm %v adsb %q", pcmAddrs, adsbAddr)
	}

	// Daemon.
	cfg := &config.Config{
		Site: "ksfo-sim-01", IngestURL: "wss://" + g.proxy.Addr() + "/v1/edge", Encoding: "cbor",
		TLS: config.TLS{DevPKI: true, ServerName: "localhost"}, DataDir: t.TempDir(), MaxClockDriftMs: 0,
		MetricsAddr: "127.0.0.1:0", Reconnect: config.Backoff{MinMs: 50, MaxMs: 500},
		ADSB: &config.ADSB{Kind: "readsb_json", URL: "http://" + adsbAddr + "/data/aircraft.json", PollMs: 500},
	}
	for i, f := range g.sc.Feeds {
		cfg.Feeds = append(cfg.Feeds, config.Feed{ID: f.ID, Label: f.Label, FrequencyKHz: f.FrequencyKHz,
			Input: config.Input{Kind: config.InputTCP, Addr: pcmAddrs[i], StallS: 5}})
	}
	cfg.Defaults()
	if err := cfg.Validate(); err != nil {
		cancel()
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(t.Output(), &slog.HandlerOptions{Level: slog.LevelWarn}))
	g.d, err = daemon.New(cfg, log, "e2e")
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	go func() { g.dDone <- g.d.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-g.dDone:
			if err != nil {
				t.Errorf("daemon: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("daemon did not stop")
		}
	})
	return g
}

// anchor is the daemon's first-frame wall time (= scenario time 0).
func (g *rig) anchor() int64 {
	g.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		var a int64
		for _, f := range g.d.Snapshot().Feeds {
			if f.AnchorMs > 0 && (a == 0 || f.AnchorMs < a) {
				a = f.AnchorMs
			}
		}
		if a > 0 {
			return a
		}
		time.Sleep(10 * time.Millisecond)
	}
	g.t.Fatal("daemon never anchored a feed clock")
	return 0
}

// sleepUntilScenario sleeps until scenario second s (wall = anchor + s/speed).
func (g *rig) sleepUntilScenario(anchor int64, s float64) {
	at := time.UnixMilli(anchor).Add(time.Duration(s / speed * float64(time.Second)))
	time.Sleep(time.Until(at))
}

// sampleClock is the scenario second the feed's next frame will be stamped with: frames are
// stamped by sample count from the anchor (20 ms each).
func (g *rig) sampleClock(feed string) float64 {
	return float64(feedSnap(g.d.Snapshot(), feed).FramesIn) * 0.02
}

// finish waits for the scenario to end and the cloud to hold everything the edge buffered.
func (g *rig) finish() {
	g.t.Helper()
	select {
	case err := <-g.simErr:
		if err != nil {
			g.t.Fatalf("simulator: %v", err)
		}
	case <-time.After(time.Duration(400/speed*float64(time.Second)) + 60*time.Second):
		g.t.Fatal("scenario did not finish")
	}
	b, err := os.ReadFile(g.truthF)
	if err != nil {
		g.t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var tr truth
		if err := json.Unmarshal([]byte(line), &tr); err != nil {
			g.t.Fatal(err)
		}
		g.truth = append(g.truth, tr)
	}
	// Let the last hang time and acks drain, then wait for backfill to settle.
	deadline := time.Now().Add(60 * time.Second)
	for {
		s := g.d.Snapshot()
		settled := s.Uplink.Connected
		for _, f := range s.Feeds {
			settled = settled && !f.Squelch.Open && f.Uplink.PendingRanges == 0 && g.cloudFrames(f.ID) == g.edgeFrames(f.ID)
		}
		if settled {
			return
		}
		if time.Now().After(deadline) {
			b, _ := json.MarshalIndent(s, "", "  ")
			g.t.Fatalf("backfill did not settle:\n%s", b)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (g *rig) edgeFrames(feed string) int {
	fr, err := g.d.Ring().Range(feed, 0, math.MaxInt64)
	if err != nil {
		g.t.Fatal(err)
	}
	return len(fr)
}

func (g *rig) cloudFrames(feed string) int {
	l, b := g.sink.Report().FeedFrames(feed)
	return len(l) + len(b)
}

// checkExact: every frame in the edge ring buffer reached the cloud exactly once, live or as
// backfill, with matching timestamps. Returns the live and backfilled counts.
func (g *rig) checkExact(feed string) (live, filled int) {
	g.t.Helper()
	rep := g.sink.Report()
	if v := rep.Violations(); len(v) > 0 {
		g.t.Fatalf("protocol violations: %v", v)
	}
	l, b := rep.FeedFrames(feed)
	frames, err := g.d.Ring().Range(feed, 0, math.MaxInt64)
	if err != nil {
		g.t.Fatal(err)
	}
	for _, f := range frames {
		tl, inL := l[f.Seq]
		tb, inB := b[f.Seq]
		switch {
		case inL == inB:
			g.t.Fatalf("%s seq %d: live=%v backfill=%v (want exactly one)", feed, f.Seq, inL, inB)
		case inL && tl != f.StartMs, inB && tb != f.StartMs:
			g.t.Fatalf("%s seq %d: cloud start %d/%d, edge %d", feed, f.Seq, tl, tb, f.StartMs)
		}
	}
	if len(l)+len(b) != len(frames) {
		g.t.Fatalf("%s: cloud holds %d frames, edge buffered %d", feed, len(l)+len(b), len(frames))
	}
	return len(l), len(b)
}

type span struct {
	open, close int64
	reason      string
}

// matchCarriers: every truth transmission on feed in [fromS, toS) scenario seconds has exactly one
// carrier that opens within 300 ms of its start and closes between end - 250 ms (squelch tail) and
// end + hang + 400 ms,
// and no carrier in that window is unexplained.
func (g *rig) matchCarriers(feed string, carriers []span, anchor int64, fromS, toS float64) int {
	g.t.Helper()
	in := func(ms int64) bool {
		s := float64(ms-anchor) / 1000
		return s >= fromS && s < toS
	}
	var want []truth
	for _, tr := range g.truth {
		if tr.FeedID == feed && in(tr.StartMs) {
			want = append(want, tr)
		}
	}
	var got []span
	for _, c := range carriers {
		if in(c.open) {
			got = append(got, c)
		}
	}
	sort.Slice(got, func(i, j int) bool { return got[i].open < got[j].open })
	if len(got) != len(want) {
		g.t.Fatalf("%s: %d carriers in [%gs,%gs), truth has %d\ncarriers %s\ntruth %s", feed, len(got), fromS, toS, len(want), fmtSpans(got, anchor), fmtTruth(want, anchor))
	}
	for i, tr := range want {
		c := got[i]
		if d := c.open - tr.StartMs; d < -300 || d > 300 {
			g.t.Errorf("%s tx at %.1fs: carrier opened %+d ms off", feed, float64(tr.StartMs-anchor)/1000, d)
		}
		// The rendered call ends with a 250 ms noise-only squelch tail; closing inside it is fine.
		if d := c.close - tr.EndMs; d < -250 || d > 700 {
			g.t.Errorf("%s tx at %.1fs: carrier closed %+d ms off", feed, float64(tr.StartMs-anchor)/1000, d)
		}
	}
	return len(want)
}

func edgeCarriers(s daemon.FeedSnapshot) []span {
	var out []span
	for _, c := range s.Carriers {
		out = append(out, span{c.OpenMs, c.CloseMs, c.Reason})
	}
	return out
}

func cloudCarriers(fs sink.FeedStats) []span {
	var out []span
	for _, c := range fs.Transmissions {
		out = append(out, span{c.OpenMs, c.CloseMs, c.Reason})
	}
	return out
}

func feedSnap(s daemon.Snapshot, id string) daemon.FeedSnapshot {
	for _, f := range s.Feeds {
		if f.ID == id {
			return f
		}
	}
	return daemon.FeedSnapshot{}
}

// ---- acceptance

// Carriers and frames reach ingest: one carrier per transmission with tight edges, every encoded
// frame delivered exactly once, a trace id per carrier, ADS-B for every aircraft, health and
// metrics served.
func TestCarriersReachIngest(t *testing.T) {
	t.Parallel()
	g := start(t, "normal_tower")
	anchor := g.anchor()
	g.finish()
	feed := g.sc.Feeds[0].ID
	fs := g.sink.Report().Feed(feed)
	n := g.matchCarriers(feed, cloudCarriers(fs), anchor, 0, 1e9)
	if live, filled := g.checkExact(feed); filled != 0 || live == 0 {
		t.Fatalf("live %d, backfilled %d on a clean network", live, filled)
	}
	if fs.TraceIDs != n {
		t.Fatalf("%d trace ids for %d carriers", fs.TraceIDs, n)
	}
	rep := g.sink.Report()
	if got := len(rep.Aircraft()); got != len(g.sc.Aircraft) {
		t.Fatalf("ADS-B for %d aircraft, scenario has %d", got, len(g.sc.Aircraft))
	}
	if rep.Sessions[0].Frames["health"] == 0 {
		t.Fatal("no health frames")
	}
	resp, err := http.Get("http://" + g.d.MetricsAddr() + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	for _, m := range []string{"feed_squelch_duty_ratio", "feed_snr_db", "feed_noise_floor_dbfs", "squelch_edge_carriers_total{feed=\"" + feed + "\"} " + strconv.Itoa(n)} {
		if !strings.Contains(string(body), m) {
			t.Fatalf("metrics missing %q", m)
		}
	}
	t.Logf("%d carriers, %d frames live, %d aircraft", n, g.cloudFrames(feed), len(rep.Aircraft()))
}

// Network killed for 2 minutes of scenario time and restored: the edge keeps squelching and
// buffering, then backfills exactly the frames the cloud missed (no gaps, no duplicates).
func TestNetworkCutBackfill(t *testing.T) {
	t.Parallel()
	g := start(t, "normal_tower")
	anchor := g.anchor()
	feed := g.sc.Feeds[0].ID
	// The outage bounds come from the edge's own sample clock, not the wall: on a loaded machine
	// the simulator runs behind its nominal speed, so wall-derived scenario times run ahead.
	g.sleepUntilScenario(anchor, 60)
	g.proxy.Cut()
	cutAt := g.sampleClock(feed)
	g.sleepUntilScenario(anchor, 180)
	restoreAt := g.sampleClock(feed)
	g.proxy.Restore()
	g.finish()

	snap := feedSnap(g.d.Snapshot(), feed)
	g.matchCarriers(feed, edgeCarriers(snap), anchor, 0, 1e9)
	live, filled := g.checkExact(feed)
	if filled == 0 {
		t.Fatal("nothing was backfilled across a 2 minute outage")
	}
	// Backfill covers the outage plus the reconnect (backoff is up to 500 ms wall = several
	// scenario seconds): from the cut to the first frame sent live again.
	l, b := g.sink.Report().FeedFrames(feed)
	resumed := int64(math.MaxInt64)
	for _, ts := range l {
		if ts >= anchor+int64(cutAt*1000) {
			resumed = min(resumed, ts)
		}
	}
	if s := float64(resumed-anchor) / 1000; s < restoreAt || s > restoreAt+30 {
		t.Fatalf("live audio resumed at %.1fs, restore was at %.1fs", s, restoreAt)
	}
	for seq, ts := range b {
		if s := float64(ts-anchor) / 1000; s < cutAt-5 || ts >= resumed {
			t.Fatalf("backfilled seq %d at %.1fs is outside the outage (%.1fs to %.1fs)", seq, s, cutAt, float64(resumed-anchor)/1000)
		}
	}
	up := g.d.Snapshot().Uplink
	if up.BackfillFailed != 0 || up.Sessions < 2 {
		t.Fatalf("uplink %+v", up)
	}
	t.Logf("%d frames live, %d backfilled, %d sessions, %d backfill uploads", live, filled, up.Sessions, snap.Uplink.BackfillUploads)
}

// Stuck carrier on Tower from 40 s: the edge force-closes it about 60 s later with reason
// forced_resquelch, reports stuck_squelch in health, keeps Ground untouched and hears Tower again
// once the carrier drops.
func TestStuckCarrierForcedResquelch(t *testing.T) {
	t.Parallel()
	g := start(t, "stuck_squelch")
	anchor := g.anchor()
	g.finish()
	tower, ground := g.sc.Feeds[0].ID, g.sc.Feeds[1].ID
	fs := g.sink.Report().Feed(tower)
	if fs.ForcedResquelch != 1 {
		t.Fatalf("%d forced re-squelches, want 1: %s", fs.ForcedResquelch, fmtSpans(cloudCarriers(fs), anchor))
	}
	if !fs.StuckReported {
		t.Fatal("health never reported stuck_squelch")
	}
	for _, c := range fs.Transmissions {
		if c.Reason != proto.CloseForcedResquelch {
			continue
		}
		if s := float64(c.OpenMs-anchor) / 1000; math.Abs(s-40) > 0.5 {
			t.Fatalf("stuck carrier opened at %.2fs, want 40s", s)
		}
		if d := float64(c.CloseMs-c.OpenMs) / 1000; d < 59.9 || d > 61 {
			t.Fatalf("forced re-squelch after %.2fs, want 60s", d)
		}
	}
	g.matchCarriers(tower, cloudCarriers(fs), anchor, 0, 39)
	g.matchCarriers(tower, cloudCarriers(fs), anchor, 165, 1e9) // recovered after the carrier dropped
	g.matchCarriers(ground, cloudCarriers(g.sink.Report().Feed(ground)), anchor, 0, 1e9)
	g.checkExact(tower)
	g.checkExact(ground)
	if st := feedSnap(g.d.Snapshot(), tower).Squelch; st.OffsetDB != 3 {
		t.Fatalf("squelch offset %v dB after one forced re-squelch, want 3", st.OffsetDB)
	}
}

// ---- helpers

func fmtSpans(s []span, anchor int64) string {
	var b strings.Builder
	for _, c := range s {
		fmt.Fprintf(&b, "[%.2f-%.2f %s] ", float64(c.open-anchor)/1000, float64(c.close-anchor)/1000, c.reason)
	}
	return b.String()
}

func fmtTruth(ts []truth, anchor int64) string {
	var b strings.Builder
	for _, t := range ts {
		fmt.Fprintf(&b, "[%.2f-%.2f] ", float64(t.StartMs-anchor)/1000, float64(t.EndMs-anchor)/1000)
	}
	return b.String()
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func envFloat(k string, def float64) float64 {
	if v, err := strconv.ParseFloat(os.Getenv(k), 64); err == nil && v > 0 {
		return v
	}
	return def
}

func mustAbs(p string) string {
	a, err := filepath.Abs(p)
	if err != nil {
		panic(err)
	}
	return a
}
