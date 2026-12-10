// Command latency is the WP5 air-to-ear latency harness (contracts/relay.md §5). It plays a live
// feed with a headless LL-HLS player, detects the simulator's coded beeps in the decoded audio,
// matches them to the simulator's beep log, and reports air_to_ear_seconds: p50, p95 and a
// histogram. It exits 0 when p50 < 3 s and p95 < 6 s, 1 when the gate fails, 2 on errors.
//
// See tools/latency/README.md.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/squelch/squelch/packages/edgekit/urlsign"
	"github.com/squelch/squelch/tools/latency/internal/beeps"
	"github.com/squelch/squelch/tools/latency/internal/player"
	"github.com/squelch/squelch/tools/latency/internal/stats"
	"github.com/squelch/squelch/tools/latency/internal/throttle"
)

const (
	exitPass  = 0
	exitFail  = 1
	exitError = 2
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

type options struct {
	url, origin, feed, rendition, keyEnv string
	beepLog, beepFeed                    string
	duration, maxLatency, expectWithin   time.Duration
	startBuffer, resumeBuffer            time.Duration
	p50, p95                             time.Duration
	minBeeps                             int
	throttle                             string
	seed                                 uint64
	report, metrics                      string
	verbose                              bool
}

func parse(args []string, stderr io.Writer) (*options, error) {
	fs := flag.NewFlagSet("latency", flag.ContinueOnError)
	fs.SetOutput(stderr)
	o := &options{}
	fs.StringVar(&o.url, "url", "", "stream URL: multivariant or Opus media playlist (a StreamGrant url)")
	fs.StringVar(&o.origin, "origin", "", "relay origin base URL, e.g. http://localhost:8088; signs a URL for --feed (instead of --url)")
	fs.StringVar(&o.feed, "feed", "", "feed id to sign a URL for (with --origin)")
	fs.StringVar(&o.rendition, "rendition", urlsign.RT, "rendition to sign (with --origin): rt or d60")
	fs.StringVar(&o.keyEnv, "signing-key-env", "URL_SIGNING_KEY_CURRENT", "environment variable holding the URL signing key (with --origin)")
	fs.StringVar(&o.beepLog, "beep-log", "", "the simulator's --beep-log file (required)")
	fs.StringVar(&o.beepFeed, "beep-feed", "", "only use beep-log lines for this feed id (default: --feed, or the feed in the URL)")
	fs.DurationVar(&o.duration, "duration", 60*time.Second, "how long to play")
	fs.DurationVar(&o.maxLatency, "max-latency", 20*time.Second, "longest air-to-ear accepted as a match; keep under 8 beep intervals")
	fs.DurationVar(&o.expectWithin, "expect-within", 6*time.Second, "beeps aired after playback started and at least this long before the end must be heard; a missing one counts as +Inf")
	fs.DurationVar(&o.startBuffer, "start-buffer", 0, "media behind the live edge at start (0 = playlist PART-HOLD-BACK)")
	fs.DurationVar(&o.resumeBuffer, "resume-buffer", 0, "media needed to resume after a stall (0 = PART-TARGET)")
	fs.DurationVar(&o.p50, "p50", 3*time.Second, "pass when p50 is below this")
	fs.DurationVar(&o.p95, "p95", 6*time.Second, "pass when p95 is below this")
	fs.IntVar(&o.minBeeps, "min-beeps", 5, "fail unless at least this many beeps are matched")
	fs.StringVar(&o.throttle, "throttle", "", "network profile for an in-process shaping proxy: none | 4g (empty: no proxy)")
	fs.Uint64Var(&o.seed, "seed", 1, "seed for the throttle's jitter and spikes")
	fs.StringVar(&o.report, "report", "", "write the JSON report here")
	fs.StringVar(&o.metrics, "metrics", "", "write air_to_ear_seconds (Prometheus text format) here")
	fs.BoolVar(&o.verbose, "v", false, "log player activity")
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	switch {
	case fs.NArg() > 0:
		return nil, fmt.Errorf("unexpected arguments: %v", fs.Args())
	case (o.url == "") == (o.origin == ""):
		return nil, errors.New("give exactly one of --url or --origin")
	case o.origin != "" && o.feed == "":
		return nil, errors.New("--origin needs --feed")
	case o.beepLog == "":
		return nil, errors.New("--beep-log is required")
	case o.duration <= 0 || o.maxLatency <= 0 || o.minBeeps < 1:
		return nil, errors.New("--duration, --max-latency and --min-beeps must be positive")
	}
	if _, ok := throttle.Profiles[o.throttle]; o.throttle != "" && !ok {
		return nil, fmt.Errorf("--throttle %q: unknown profile (none, 4g)", o.throttle)
	}
	return o, nil
}

// streamURL returns the URL to play, signing one when --origin is given.
func (o *options) streamURL(now time.Time) (string, error) {
	if o.url != "" {
		return o.url, nil
	}
	s, err := urlsign.New(os.Getenv(o.keyEnv), "")
	if err != nil {
		return "", fmt.Errorf("%s: %w", o.keyEnv, err)
	}
	p, err := s.Path(o.feed, o.rendition, now.Add(urlsign.TTL), "opus.m3u8")
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(o.origin, "/") + p, nil
}

// feedOf extracts {feed_id} from /v1/live/{feed_id}/...
func feedOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	el := strings.Split(u.Path, "/")
	if len(el) > 3 && el[1] == "v1" && el[2] == "live" {
		return el[3]
	}
	return ""
}

// Report is the JSON report.
type Report struct {
	URL        string          `json:"url"` // token redacted
	Feed       string          `json:"feed_id,omitempty"`
	Profile    string          `json:"profile"`
	DurationS  float64         `json:"duration_s"`
	Thresholds map[string]any  `json:"thresholds"`
	Pass       bool            `json:"pass"`
	Reasons    []string        `json:"reasons,omitempty"`
	AirToEar   stats.Summary   `json:"air_to_ear_seconds"`
	Histogram  stats.Histogram `json:"histogram"`
	Matched    []beeps.Match   `json:"matched"`
	Missed     []beeps.Record  `json:"missed"`
	Unmatched  int             `json:"unmatched_onsets"`
	Player     *player.Result  `json:"player"`
	Throttle   *throttle.Stats `json:"throttle,omitempty"`
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	o, err := parse(args, stderr)
	if err != nil {
		if !errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(stderr, "latency:", err)
		}
		return exitError
	}
	logf := func(f string, a ...any) { fmt.Fprintf(stderr, f+"\n", a...) }
	stream, err := o.streamURL(time.Now())
	if err != nil {
		logf("latency: %v", err)
		return exitError
	}
	feed := o.beepFeed
	if feed == "" {
		feed = o.feed
	}
	if feed == "" {
		feed = feedOf(stream)
	}

	playURL := stream
	var proxy *throttle.Proxy
	if o.throttle != "" {
		var stop func()
		if playURL, proxy, stop, err = startProxy(stream, throttle.Profiles[o.throttle], o.seed); err != nil {
			logf("latency: throttle: %v", err)
			return exitError
		}
		defer stop()
		logf("latency: shaping through %s profile %+v", o.throttle, proxy.Profile)
	}

	cfg := player.Config{URL: playURL, StartBuffer: o.startBuffer, ResumeBuffer: o.resumeBuffer}
	if o.verbose {
		cfg.Logf = logf
		cfg.OnHeard = func(h beeps.Heard) {
			logf("latency: heard %.0f Hz at media %s", h.FreqHz, time.Unix(0, int64(h.Media)).UTC().Format("15:04:05.000"))
		}
	}
	pctx, cancel := context.WithTimeout(ctx, o.duration)
	res, err := player.Run(pctx, cfg)
	cancel()
	end := time.Now()
	if err != nil {
		logf("latency: %v", err)
		return exitError
	}
	if ctx.Err() != nil {
		logf("latency: interrupted")
		return exitError
	}

	recs, err := beeps.ReadFile(o.beepLog, feed)
	if err != nil {
		logf("latency: beep log: %v", err)
		return exitError
	}
	if w := classRepeat(recs); w > 0 && w <= o.maxLatency {
		logf("latency: warning: beep frequencies repeat every %s, not longer than --max-latency %s; matches may be ambiguous", w, o.maxLatency)
	}
	m := beeps.Do(res.Heard, recs, beeps.Options{MaxLatency: o.maxLatency, From: res.StartWall, To: end.Add(-o.expectWithin)})
	lat := m.Latencies()
	sum := stats.Summarize(lat)

	profile := o.throttle
	if profile == "" {
		profile = "none"
	}
	rep := Report{
		URL: redactURL(stream), Feed: feed, Profile: profile, DurationS: o.duration.Seconds(),
		Thresholds: map[string]any{"p50_seconds": o.p50.Seconds(), "p95_seconds": o.p95.Seconds(), "min_beeps": o.minBeeps},
		AirToEar:   sum, Histogram: stats.NewHistogram(lat, stats.DefaultBuckets),
		Matched: m.Matched, Missed: m.Missed, Unmatched: len(m.Unmatched), Player: res,
	}
	if proxy != nil {
		st := proxy.Stats()
		rep.Throttle = &st
	}
	if len(m.Matched) < o.minBeeps {
		rep.Reasons = append(rep.Reasons, fmt.Sprintf("%d beeps matched, need %d", len(m.Matched), o.minBeeps))
	}
	if !(sum.P50 < o.p50.Seconds()) {
		rep.Reasons = append(rep.Reasons, fmt.Sprintf("p50 %s ≥ %s", fmtS(sum.P50), o.p50))
	}
	if !(sum.P95 < o.p95.Seconds()) {
		rep.Reasons = append(rep.Reasons, fmt.Sprintf("p95 %s ≥ %s", fmtS(sum.P95), o.p95))
	}
	rep.Pass = len(rep.Reasons) == 0

	printReport(stdout, &rep)
	if o.report != "" {
		if err := writeJSON(o.report, &rep); err != nil {
			logf("latency: report: %v", err)
			return exitError
		}
	}
	if o.metrics != "" {
		if err := writeMetrics(o.metrics, &rep); err != nil {
			logf("latency: metrics: %v", err)
			return exitError
		}
	}
	if !rep.Pass {
		return exitFail
	}
	return exitPass
}

// classRepeat estimates how often a beep frequency repeats: 8 × the median beep interval.
func classRepeat(recs []beeps.Record) time.Duration {
	if len(recs) < 3 {
		return 0
	}
	d := make([]float64, 0, len(recs)-1)
	for i := 1; i < len(recs); i++ {
		d = append(d, float64(recs[i].AirMs-recs[i-1].AirMs))
	}
	return 8 * time.Duration(stats.Percentile(d, 50)) * time.Millisecond
}

// startProxy serves a throttling proxy to the stream's origin on a loopback port and returns
// the stream URL rewritten to go through it. Relative playlist URIs then resolve through it too.
func startProxy(stream string, p throttle.Profile, seed uint64) (string, *throttle.Proxy, func(), error) {
	u, err := url.Parse(stream)
	if err != nil {
		return "", nil, nil, err
	}
	target := &url.URL{Scheme: u.Scheme, Host: u.Host}
	proxy := throttle.New(target, p, seed)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, nil, err
	}
	srv := &http.Server{Handler: proxy, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	pu := *u
	pu.Scheme, pu.Host = "http", ln.Addr().String()
	return pu.String(), proxy, func() { _ = srv.Close() }, nil
}

func redactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	u.RawQuery = ""
	if el := strings.Split(u.Path, "/"); len(el) > 5 && el[1] == "v1" && el[2] == "live" {
		el[5] = "REDACTED"
		u.Path, u.RawPath = strings.Join(el, "/"), ""
	}
	return u.String()
}

func fmtS(v float64) string {
	switch {
	case math.IsNaN(v):
		return "n/a"
	case math.IsInf(v, 1):
		return "never"
	}
	return fmt.Sprintf("%.3fs", v)
}

func printReport(w io.Writer, r *Report) {
	fmt.Fprintf(w, "air-to-ear latency  feed=%s  profile=%s  played %.0fs  live offset %d ms  stalls %d (%d ms)\n",
		r.Feed, r.Profile, r.DurationS, r.Player.LiveOffsetMs, len(r.Player.Stalls), r.Player.StallMs)
	fmt.Fprintf(w, "%5s  %7s  %-12s  %8s  %8s\n", "beep", "freq", "air (UTC)", "lag", "air→ear")
	for _, m := range r.Matched {
		fmt.Fprintf(w, "%5d  %5.0fHz  %-12s  %6dms  %8s\n", m.I, m.FreqHz, time.UnixMilli(m.AirMs).UTC().Format("15:04:05.000"), m.MediaLagMs, fmtS(m.AirToEarS))
	}
	for _, m := range r.Missed {
		fmt.Fprintf(w, "%5d  %5.0fHz  %-12s  %8s  %8s\n", m.I, m.FreqHz, time.UnixMilli(m.AirMs).UTC().Format("15:04:05.000"), "-", "missed")
	}
	verdict := "PASS"
	if !r.Pass {
		verdict = "FAIL: " + strings.Join(r.Reasons, "; ")
	}
	fmt.Fprintf(w, "beeps matched %d, missed %d, unmatched onsets %d\np50 %s  p95 %s  (gate p50 < %.0fs, p95 < %.0fs)\n%s\n",
		len(r.Matched), len(r.Missed), r.Unmatched, fmtS(r.AirToEar.P50), fmtS(r.AirToEar.P95),
		r.Thresholds["p50_seconds"], r.Thresholds["p95_seconds"], verdict)
}

// writeJSON writes the report; NaN and ±Inf summary values (no samples, missed beeps) become null.
func writeJSON(path string, r *Report) error {
	type summary struct {
		Count int      `json:"count"`
		P50   *float64 `json:"p50"`
		P95   *float64 `json:"p95"`
		Min   *float64 `json:"min"`
		Max   *float64 `json:"max"`
		Mean  *float64 `json:"mean"`
	}
	fin := func(v float64) *float64 {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil
		}
		return &v
	}
	s := r.AirToEar
	out := struct {
		*Report
		AirToEar summary `json:"air_to_ear_seconds"`
	}{r, summary{s.Count, fin(s.P50), fin(s.P95), fin(s.Min), fin(s.Max), fin(s.Mean)}}
	b, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

func writeMetrics(path string, r *Report) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	labels := map[string]string{"feed": r.Feed, "profile": r.Profile}
	if err := r.Histogram.WriteProm(f, "air_to_ear_seconds", "Air-to-ear latency of simulator beeps at a headless LL-HLS player (contracts/relay.md 5); missed beeps count as +Inf.", labels); err != nil {
		f.Close()
		return err
	}
	pass := 0
	if r.Pass {
		pass = 1
	}
	fmt.Fprintf(f, "# HELP latency_harness_pass 1 when p50 and p95 are under the gate.\n# TYPE latency_harness_pass gauge\nlatency_harness_pass{feed=%q,profile=%q} %d\n", r.Feed, r.Profile, pass)
	fmt.Fprintf(f, "# HELP latency_harness_beeps_missed Expected beeps never heard.\n# TYPE latency_harness_beeps_missed gauge\nlatency_harness_beeps_missed{feed=%q,profile=%q} %d\n", r.Feed, r.Profile, len(r.Missed))
	return f.Close()
}
