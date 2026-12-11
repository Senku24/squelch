// Command loadtest runs Squelch's WP15 load tests:
//
//	loadtest cdn  ...   LL-HLS spike (synthetic listener mix or CDN log replay at N x)
//	loadtest ws   ...   WebSocket fan-out (target 50k connections)
//
// Each writes report.json and summary.txt to --out and exits 1 when an SLO check fails.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/squelch/squelch/tools/loadtest/internal/cdn"
	"github.com/squelch/squelch/tools/loadtest/internal/profile"
	"github.com/squelch/squelch/tools/loadtest/internal/report"
	"github.com/squelch/squelch/tools/loadtest/internal/wsload"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var (
		rep *report.Report
		txt string
		err error
		out string
	)
	switch os.Args[1] {
	case "cdn":
		rep, txt, out, err = runCDN(ctx, os.Args[2:])
	case "ws":
		rep, txt, out, err = runWS(ctx, os.Args[2:])
	case "-h", "--help", "help":
		usage()
		return
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "loadtest:", err)
		os.Exit(2)
	}
	if err := rep.Save(out, txt); err != nil {
		fmt.Fprintln(os.Stderr, "loadtest: write report:", err)
		os.Exit(2)
	}
	if !rep.Pass {
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `usage:
  loadtest cdn --stream-url URL [--profile push|SPEC] [--replay LOG --multiplier 100] [flags]
  loadtest ws  --api URL [--conns 50000] [--connect-rate 1000] [--token-file F] [flags]
run "loadtest cdn -h" or "loadtest ws -h" for flags. See tools/loadtest/README.md.
`)
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// grantURL fetches a StreamGrant (GET /v1/feeds/{id}/stream) with a fresh anonymous session.
func grantURL(ctx context.Context, api, feed, storefront string) (string, error) {
	toks, err := wsload.MintTokens(ctx, api, storefront, 1, 1, uint64(time.Now().UnixNano()))
	if err != nil {
		return "", err
	}
	api = strings.TrimSuffix(strings.TrimSuffix(api, "/"), "/v1")
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, api+"/v1/feeds/"+feed+"/stream", nil)
	req.Header.Set("Authorization", "Bearer "+toks[0])
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("stream grant: HTTP %d: %s", resp.StatusCode, b)
	}
	var g struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(b, &g); err != nil || g.URL == "" {
		return "", fmt.Errorf("stream grant: bad body %s", b)
	}
	return g.URL, nil
}

func runCDN(ctx context.Context, args []string) (*report.Report, string, string, error) {
	fs := flag.NewFlagSet("cdn", flag.ExitOnError)
	streamURL := fs.String("stream-url", env("LOADTEST_STREAM_URL", ""), "StreamGrant.url through the CDN (…/{token}/opus.m3u8); or use --api + --feed")
	d60URL := fs.String("d60-stream-url", env("LOADTEST_D60_STREAM_URL", ""), "optional d60 grant for replayed d60 requests")
	api := fs.String("api", env("LOADTEST_API_URL", ""), "API base URL used to fetch a grant when --stream-url is empty")
	feed := fs.String("feed", env("LOADTEST_FEED", "0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b"), "feed id for --api grant (default: dev seed SFO Tower)")
	cdnBase := fs.String("cdn-base", env("LOADTEST_CDN_BASE", ""), "rewrite the grant's scheme+host to this CDN origin (e.g. https://cdn.squelch.example)")
	prof := fs.String("profile", "push", `rate profile: "push" (base→mult x spike), "const", or "0s:50,30s:5000,5m:5000"`)
	base := fs.Float64("base-rps", 50, "push/const: baseline requests per second")
	mult := fs.Float64("mult", 100, "push: spike multiplier (C8: 100)")
	hold := fs.Duration("hold", 3*time.Minute, "push: time at peak; const: run length")
	poisson := fs.Bool("poisson", true, "Poisson arrivals (independent listeners) instead of uniform spacing")
	mix := fs.String("mix", "", "synthetic request mix, e.g. part_hint=30,playlist_block=40,part=15,segment=10,playlist=4,init=1")
	replay := fs.String("replay", "", "CDN access log to replay (offset_ms|RFC3339 path, or JSON lines)")
	multiplier := fs.Int("multiplier", 100, "replay: copies of each logged request")
	speed := fs.Float64("speed", 1, "replay: time compression (1 = real time)")
	jitter := fs.Duration("jitter", time.Second, "replay: spread copies of one request over this window")
	maxInFlight := fs.Int("max-in-flight", 20000, "concurrent request bound; arrivals beyond it count as saturated (run invalid)")
	timeout := fs.Duration("timeout", 10*time.Second, "per-request timeout")
	originMetrics := fs.String("origin-metrics", env("LOADTEST_ORIGIN_METRICS", ""), "relay /metrics URL (e.g. http://localhost:9112/metrics) to check request collapsing")
	scrape := fs.Duration("scrape-every", 5*time.Second, "rate window / metrics scrape interval")
	baseline := fs.Duration("baseline", 60*time.Second, "pre-spike window for growth ratios")
	maxErr := fs.Float64("max-error-rate", 0.001, "SLO: max error ratio")
	mediaP95 := fs.Duration("max-media-p95", 400*time.Millisecond, "SLO: part/segment p95")
	mediaP99 := fs.Duration("max-media-p99", time.Second, "SLO: part/segment p99")
	plP95 := fs.Duration("max-playlist-p95", 300*time.Millisecond, "SLO: non-blocking playlist p95")
	blockP99 := fs.Duration("max-blocking-p99", 6500*time.Millisecond, "SLO: blocking reload / preload-hint p99 (3 x target + slack)")
	originGrowth := fs.Float64("max-origin-growth", 3, "SLO: origin peak/baseline request-rate ratio")
	seed := fs.Uint64("seed", uint64(time.Now().UnixNano()), "random seed")
	out := fs.String("out", ".loadtest/cdn", "report directory")
	_ = fs.Parse(args)

	if *streamURL == "" {
		if *api == "" {
			return nil, "", "", fmt.Errorf("need --stream-url or --api (to fetch a grant)")
		}
		u, err := grantURL(ctx, *api, *feed, "US")
		if err != nil {
			return nil, "", "", err
		}
		*streamURL = u
	}
	if *cdnBase != "" {
		*streamURL = rehost(*streamURL, *cdnBase)
		if *d60URL != "" {
			*d60URL = rehost(*d60URL, *cdnBase)
		}
	}
	cfg := cdn.Config{
		StreamURL: *streamURL, D60StreamURL: *d60URL, Poisson: *poisson, MaxInFlight: *maxInFlight, Timeout: *timeout,
		OriginMetrics: *originMetrics, ScrapeEvery: *scrape, Baseline: *baseline,
		MaxErrorRate: *maxErr, MaxMediaP95: *mediaP95, MaxMediaP99: *mediaP99, MaxPlaylistP95: *plP95,
		MaxBlockingP99: *blockP99, MaxOriginGrowth: *originGrowth, Seed: *seed,
	}
	if *replay != "" {
		f, err := os.Open(*replay)
		if err != nil {
			return nil, "", "", err
		}
		entries, skipped, err := cdn.ParseLog(f)
		f.Close()
		if err != nil {
			return nil, "", "", err
		}
		if len(entries) == 0 {
			return nil, "", "", fmt.Errorf("%s: no relay media requests (skipped %d lines)", *replay, skipped)
		}
		cfg.ReplayLog, cfg.ReplayEntries, cfg.Multiplier, cfg.Speed = *replay, entries, *multiplier, *speed
		cfg.Replay = cdn.NewReplaySource(entries, *multiplier, *speed, *jitter, *seed)
		cfg.ProfileText = fmt.Sprintf("replay %d entries x%d at %.2gx speed (skipped %d lines)", len(entries), *multiplier, *speed, skipped)
		if *baseline == 60*time.Second {
			cfg.Baseline = cfg.Replay.Span() / 10 // first tenth of the log
		}
	} else {
		var p profile.Profile
		var err error
		switch *prof {
		case "push":
			p = profile.Push(*base, *mult, *hold)
		case "const":
			p = profile.Constant(*base, *hold)
		default:
			p, err = profile.Parse(*prof)
		}
		if err != nil {
			return nil, "", "", err
		}
		cfg.Profile, cfg.ProfileText = p, fmt.Sprintf("%s: %v (peak %.0f/s, %.0f requests, %s)", *prof, []profile.Point(p), p.Peak(), p.Total(), p.Duration())
		ref, _ := cdn.ParsePath(*streamURL)
		cfg.Mix = cdn.DefaultMix(ref.Rendition)
		if *mix != "" {
			m, err := cdn.ParseMix(*mix)
			if err != nil {
				return nil, "", "", err
			}
			cfg.Mix = m
		}
	}
	rep, txt, err := cdn.Run(ctx, cfg)
	return rep, txt, *out, err
}

func rehost(raw, base string) string {
	i := strings.Index(raw, "/v1/live/")
	if i < 0 {
		return raw
	}
	return strings.TrimSuffix(base, "/") + raw[i:]
}

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ";") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

func runWS(ctx context.Context, args []string) (*report.Report, string, string, error) {
	fs := flag.NewFlagSet("ws", flag.ExitOnError)
	api := fs.String("api", env("LOADTEST_API_URL", "http://localhost:8080"), "API base URL (WS URL derived as /v1/ws)")
	wsURL := fs.String("ws-url", "", "override the WebSocket URL")
	conns := fs.Int("conns", 50000, "connections to open")
	rate := fs.Float64("connect-rate", 1000, "new connections per second")
	hold := fs.Duration("hold", 2*time.Minute, "time every connection stays open after the ramp completes")
	tokenFile := fs.String("token-file", env("LOADTEST_TOKEN_FILE", ""), "file with one access token per line (else mint via POST /v1/session)")
	sessions := fs.Int("sessions", 1000, "tokens to mint when no token file (connections share them round-robin)")
	sessionConc := fs.Int("session-concurrency", 32, "concurrent session mints")
	storefront := fs.String("storefront", "US", "storefront for minted sessions")
	var bboxes, feeds, locals multiFlag
	fs.Var(&bboxes, "bbox", `bbox "w,s,e,n" to subscribe (repeatable; default SFO area)`)
	fs.Var(&feeds, "feed", "feed id to subscribe (repeatable, up to 3)")
	fs.Var(&locals, "local-addr", "source IP to dial from (repeatable; spreads ephemeral ports)")
	aircraft := fs.String("aircraft", "", "icao24 for an aircraft subscription")
	noBBox := fs.Bool("no-bbox", false, "do not subscribe to any bbox")
	ping := fs.Duration("ping-every", 20*time.Second, "client ping interval (contract: 20 s)")
	dial := fs.Duration("dial-timeout", 15*time.Second, "dial + upgrade timeout")
	apiMetrics := fs.String("api-metrics", env("LOADTEST_API_METRICS", ""), "API /metrics URL (e.g. http://localhost:9113/metrics) for shedding and server memory")
	scrape := fs.Duration("scrape-every", 5*time.Second, "metrics scrape interval")
	minConn := fs.Float64("min-connect-success", 0.999, "SLO: connect success ratio")
	connP95 := fs.Duration("max-connect-p95", 3*time.Second, "SLO: connect latency p95")
	posP95 := fs.Duration("max-position-p95", 2*time.Second, "SLO: positions end-to-end delay p95")
	posP99 := fs.Duration("max-position-p99", 5*time.Second, "SLO: positions end-to-end delay p99")
	minRate := fs.Float64("min-position-rate", 0.9, "SLO: positions messages per bbox subscription per second")
	maxDrop := fs.Float64("max-drop-rate", 0.001, "SLO: unexpected disconnects / connected")
	seed := fs.Uint64("seed", uint64(time.Now().UnixNano()), "random seed")
	out := fs.String("out", ".loadtest/ws", "report directory")
	_ = fs.Parse(args)

	cfg := wsload.Config{
		APIURL: *api, WSURL: *wsURL, Conns: *conns, ConnectRate: *rate, Hold: *hold, TokenFile: *tokenFile, Sessions: *sessions,
		Storefront: *storefront, Feeds: feeds, Aircraft: *aircraft, PingEvery: *ping, LocalAddrs: locals, DialTimeout: *dial,
		APIMetrics: *apiMetrics, ScrapeEvery: *scrape, Seed: *seed,
		MinConnectSuccess: *minConn, MaxConnectP95: *connP95, MaxPositionP95: *posP95, MaxPositionP99: *posP99,
		MinPositionRate: *minRate, MaxDropRate: *maxDrop,
	}
	if !*noBBox {
		if len(bboxes) == 0 {
			bboxes = multiFlag{"-122.6,37.4,-122.2,37.8"}
		}
		for _, s := range bboxes {
			b, err := wsload.ParseBBox(s)
			if err != nil {
				return nil, "", "", err
			}
			cfg.BBoxes = append(cfg.BBoxes, b)
		}
	}
	if len(feeds) > 3 {
		return nil, "", "", fmt.Errorf("at most 3 feed subscriptions per connection (contracts/websocket.md)")
	}
	if *conns <= 0 || *rate <= 0 {
		return nil, "", "", fmt.Errorf("--conns and --connect-rate must be positive")
	}
	var tokens []string
	var err error
	if *tokenFile != "" {
		tokens, err = wsload.LoadTokens(*tokenFile)
	} else {
		n := min(*sessions, *conns)
		fmt.Fprintf(os.Stderr, "minting %d anonymous sessions at %s...\n", n, *api)
		tokens, err = wsload.MintTokens(ctx, *api, *storefront, n, *sessionConc, *seed)
	}
	if err != nil {
		return nil, "", "", err
	}
	rep, txt, err := wsload.Run(ctx, cfg, tokens)
	return rep, txt, *out, err
}
