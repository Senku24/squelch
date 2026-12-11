package cdn

import (
	"context"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/squelch/squelch/tools/loadtest/internal/profile"
	"github.com/squelch/squelch/tools/loadtest/internal/promscrape"
	"github.com/squelch/squelch/tools/loadtest/internal/report"
	"github.com/squelch/squelch/tools/loadtest/internal/stats"
)

// Config drives one CDN load run.
type Config struct {
	StreamURL     string           `json:"stream_url"`               // StreamGrant.url (…/{token}/opus.m3u8), through the CDN
	D60StreamURL  string           `json:"d60_stream_url,omitempty"` // optional d60 grant for replayed d60 requests
	Profile       profile.Profile  `json:"-"`
	ProfileText   string           `json:"profile"`
	Poisson       bool             `json:"poisson"`
	Mix           map[Kind]float64 `json:"mix,omitempty"` // synthetic mode weights
	ReplayLog     string           `json:"replay_log,omitempty"`
	Replay        *ReplaySource    `json:"-"`
	ReplayEntries []LogEntry       `json:"-"`
	Multiplier    int              `json:"multiplier,omitempty"`
	Speed         float64          `json:"speed,omitempty"`
	MaxInFlight   int              `json:"max_in_flight"`
	Timeout       time.Duration    `json:"timeout"`
	OriginMetrics string           `json:"origin_metrics,omitempty"` // relay /metrics (relay_requests_total)
	ScrapeEvery   time.Duration    `json:"scrape_every"`
	Baseline      time.Duration    `json:"baseline"` // window treated as pre-spike baseline

	// Thresholds.
	MaxErrorRate    float64       `json:"max_error_rate"`
	MaxMediaP95     time.Duration `json:"max_media_p95"`
	MaxMediaP99     time.Duration `json:"max_media_p99"`
	MaxPlaylistP95  time.Duration `json:"max_playlist_p95"`
	MaxBlockingP99  time.Duration `json:"max_blocking_p99"`
	MaxOriginGrowth float64       `json:"max_origin_growth"`
	Seed            uint64        `json:"seed"`
}

// DefaultMix models listeners at the live edge of an rt stream: most traffic is blocking
// playlist reloads and preload-hinted parts, a little is session starts and segment fetches.
func DefaultMix(rendition string) map[Kind]float64 {
	if rendition == "d60" {
		return map[Kind]float64{KindPlaylist: 30, KindSegment: 65, KindInit: 5}
	}
	return map[Kind]float64{KindPlaylistBlock: 40, KindPartHint: 30, KindPart: 15, KindSegment: 10, KindPlaylist: 4, KindInit: 1}
}

// ParseMix reads "part=45,playlist_block=45,segment=10".
func ParseMix(s string) (map[Kind]float64, error) {
	out := map[Kind]float64{}
	valid := map[Kind]bool{KindMaster: true, KindPlaylist: true, KindPlaylistBlock: true, KindInit: true, KindSegment: true, KindPart: true, KindPartHint: true}
	for _, part := range strings.Split(s, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			return nil, fmt.Errorf("mix: %q is not kind=weight", part)
		}
		if !valid[Kind(k)] {
			return nil, fmt.Errorf("mix: unknown kind %q", k)
		}
		w, err := strconv.ParseFloat(v, 64)
		if err != nil || w < 0 {
			return nil, fmt.Errorf("mix: bad weight %q", v)
		}
		out[Kind(k)] = w
	}
	return out, nil
}

type picker struct {
	kinds []Kind
	cum   []float64
}

func newPicker(mix map[Kind]float64) picker {
	var p picker
	keys := make([]string, 0, len(mix))
	for k := range mix {
		keys = append(keys, string(k))
	}
	sort.Strings(keys)
	total := 0.0
	for _, k := range keys {
		if mix[Kind(k)] <= 0 {
			continue
		}
		total += mix[Kind(k)]
		p.kinds = append(p.kinds, Kind(k))
		p.cum = append(p.cum, total)
	}
	for i := range p.cum {
		p.cum[i] /= total
	}
	return p
}

func (p picker) pick(u float64) Kind {
	for i, c := range p.cum {
		if u < c {
			return p.kinds[i]
		}
	}
	return p.kinds[len(p.kinds)-1]
}

// edgeTracker polls the media playlist so synthetic requests target the live edge.
type edgeTracker struct {
	mu   sync.RWMutex
	edge LiveEdge
}

func (t *edgeTracker) get() LiveEdge { t.mu.RLock(); defer t.mu.RUnlock(); return t.edge }

func (t *edgeTracker) poll(ctx context.Context, c *http.Client, playlistURL string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, playlistURL, nil)
	if err != nil {
		return err
	}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("playlist %s: HTTP %d", playlistURL, resp.StatusCode)
	}
	e, err := ParsePlaylist(resp.Body)
	if err != nil {
		return err
	}
	t.mu.Lock()
	t.edge = e
	t.mu.Unlock()
	return nil
}

// Results is the measured outcome.
type Results struct {
	Requests      uint64                 `json:"requests"`
	Errors        uint64                 `json:"errors"`
	ErrorRate     float64                `json:"error_rate"`
	Saturated     uint64                 `json:"saturated"`
	Bytes         uint64                 `json:"bytes"`
	ClientRPS     float64                `json:"client_rps_avg"`
	Status        map[string]uint64      `json:"status"`
	ErrorKinds    map[string]uint64      `json:"error_kinds"`
	Cache         map[string]uint64      `json:"cache"`
	Latency       map[Kind]stats.Summary `json:"latency_by_kind"`
	All           stats.Summary          `json:"latency_all"`
	ScheduleLag   stats.Summary          `json:"schedule_lag"`
	ClientWindows []Rate                 `json:"client_rps_windows"`
	OriginWindows []Rate                 `json:"origin_rps_windows,omitempty"`
	OriginGrowth  float64                `json:"origin_growth,omitempty"`
	ClientGrowth  float64                `json:"client_growth,omitempty"`
	ReplaySkipped int                    `json:"replay_skipped,omitempty"`
}

// Rate is a per-second rate over one window ending at T (offset from start).
type Rate struct {
	T      float64 `json:"t_s"`
	PerSec float64 `json:"per_sec"`
}

// Point is a cumulative counter value at offset T seconds.
type Point struct {
	T, V float64
}

// Rates turns cumulative counter samples into per-window rates. Counter resets (V drops)
// treat the new value as the increment.
func Rates(pts []Point) []Rate {
	var out []Rate
	for i := 1; i < len(pts); i++ {
		dt := pts[i].T - pts[i-1].T
		if dt <= 0 {
			continue
		}
		dv := pts[i].V - pts[i-1].V
		if dv < 0 {
			dv = pts[i].V
		}
		out = append(out, Rate{T: pts[i].T, PerSec: dv / dt})
	}
	return out
}

// Growth is the peak window rate divided by the mean rate of windows ending at or before
// baseline (floored at 1/s so an idle baseline does not divide by zero).
func Growth(rates []Rate, baseline float64) float64 {
	var sum float64
	var n int
	peak := 0.0
	for _, r := range rates {
		if r.T <= baseline {
			sum += r.PerSec
			n++
		}
		if r.PerSec > peak {
			peak = r.PerSec
		}
	}
	base := 1.0
	if n > 0 && sum/float64(n) > 1 {
		base = sum / float64(n)
	}
	return peak / base
}

func cacheStatus(h http.Header) string {
	for _, k := range []string{"CF-Cache-Status", "X-Cache", "X-Cache-Status", "Cdn-Cache"} {
		if v := strings.ToUpper(h.Get(k)); v != "" {
			switch {
			case strings.Contains(v, "HIT"):
				return "hit"
			case strings.Contains(v, "MISS"), strings.Contains(v, "EXPIRED"), strings.Contains(v, "BYPASS"), strings.Contains(v, "DYNAMIC"):
				return "miss"
			}
		}
	}
	if a, err := strconv.Atoi(h.Get("Age")); err == nil && a > 0 {
		return "hit"
	}
	return "unknown"
}

// Run executes the load test and returns the report.
func Run(ctx context.Context, cfg Config) (*report.Report, string, error) {
	base, codec, err := StreamBase(cfg.StreamURL)
	if err != nil {
		return nil, "", err
	}
	baseRef, _ := ParsePath(cfg.StreamURL)
	tr := &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		MaxIdleConns:        0,
		MaxIdleConnsPerHost: cfg.MaxInFlight,
		IdleConnTimeout:     90 * time.Second,
		ForceAttemptHTTP2:   true,
	}
	client := &http.Client{Transport: tr, Timeout: cfg.Timeout}

	tracker := &edgeTracker{}
	playlistURL := base + codec + ".m3u8"
	if err := tracker.poll(ctx, client, playlistURL); err != nil {
		return nil, "", fmt.Errorf("initial playlist fetch (is the stream URL fresh and the feed live?): %w", err)
	}

	var src profile.Source
	var rewriter *Rewriter
	pick := newPicker(cfg.Mix)
	if cfg.Replay != nil {
		bases := map[string]string{baseRef.Rendition: base}
		if cfg.D60StreamURL != "" {
			if b2, _, err := StreamBase(cfg.D60StreamURL); err == nil {
				bases["d60"] = b2
			}
		}
		live := tracker.get().LastSegment
		if baseRef.Rendition == "d60" {
			live += d60LagSegments
		}
		rewriter = NewRewriter(cfg.ReplayEntries, bases, base, cfg.Speed, live)
		src = cfg.Replay
	} else {
		src = profile.NewArrivals(cfg.Profile, cfg.Poisson, cfg.Seed)
	}

	var (
		hAll      = stats.NewHistogram()
		hLag      = stats.NewHistogram()
		byKind    sync.Map // Kind → *stats.Histogram
		status    = stats.NewCounter()
		errKinds  = stats.NewCounter()
		cache     = stats.NewCounter()
		requests  atomic.Uint64
		errorsN   atomic.Uint64
		saturated atomic.Uint64
		bytesN    atomic.Uint64
	)
	hist := func(k Kind) *stats.Histogram {
		v, _ := byKind.LoadOrStore(k, stats.NewHistogram())
		return v.(*stats.Histogram)
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	start := time.Now()

	// Background: live edge tracking and cumulative counters for rate windows.
	var (
		mu         sync.Mutex
		clientPts  = []Point{{0, 0}}
		originPts  []Point
		originBase float64
	)
	if snap, err := promscrape.Fetch(ctx, cfg.OriginMetrics); err == nil && snap != nil {
		originBase = snap.Sum("relay_requests_total", nil)
		originPts = append(originPts, Point{0, 0})
	}
	var bg sync.WaitGroup
	bg.Add(2)
	go func() {
		defer bg.Done()
		t := time.NewTicker(400 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-t.C:
				_ = tracker.poll(runCtx, client, playlistURL)
			}
		}
	}()
	go func() {
		defer bg.Done()
		t := time.NewTicker(cfg.ScrapeEvery)
		defer t.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-t.C:
				el := time.Since(start).Seconds()
				mu.Lock()
				clientPts = append(clientPts, Point{el, float64(requests.Load())})
				mu.Unlock()
				if cfg.OriginMetrics != "" {
					if snap, err := promscrape.Fetch(runCtx, cfg.OriginMetrics); err == nil {
						mu.Lock()
						originPts = append(originPts, Point{el, snap.Sum("relay_requests_total", nil) - originBase})
						mu.Unlock()
					}
				}
			}
		}
	}()

	rngPool := sync.Pool{New: func() any { return rand.New(rand.NewPCG(rand.Uint64(), rand.Uint64())) }}

	fire := func(k int, intended time.Time) {
		hLag.Record(time.Since(intended))
		var target string
		var kind Kind
		if rewriter != nil {
			e, err := cfg.Replay.Entry(k)
			if err != nil {
				errKinds.Inc("replay_index")
				return
			}
			target, kind = rewriter.URL(e.Ref)
			if kind == KindPart {
				// A part at or after the live edge is a preload-hint style blocking fetch.
				if edge := tracker.get(); e.Ref.MSN >= 0 {
					if m, p, ok := edge.LastPublishedPart(); ok {
						if r2, ok2 := ParsePath(target); ok2 && (r2.MSN > m || (r2.MSN == m && r2.Part > p)) {
							kind = KindPartHint
						}
					}
				}
			}
		} else {
			r := rngPool.Get().(*rand.Rand)
			kind = pick.pick(r.Float64())
			rngPool.Put(r)
			target = synthURL(base, codec, kind, tracker.get())
			if target == "" {
				errKinds.Inc("no_live_edge")
				errorsN.Add(1)
				requests.Add(1)
				return
			}
		}
		requests.Add(1)
		req, err := http.NewRequestWithContext(runCtx, http.MethodGet, target, nil)
		if err != nil {
			errorsN.Add(1)
			errKinds.Inc("bad_request")
			return
		}
		resp, err := client.Do(req)
		if err != nil {
			if runCtx.Err() != nil {
				return // shutdown, not a server error
			}
			errorsN.Add(1)
			errKinds.Inc(classifyErr(err))
			hAll.Record(time.Since(intended))
			hist(kind).Record(time.Since(intended))
			return
		}
		n, _ := io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		lat := time.Since(intended)
		bytesN.Add(uint64(n))
		status.Inc(strconv.Itoa(resp.StatusCode))
		cache.Inc(cacheStatus(resp.Header))
		if resp.StatusCode >= 400 {
			errorsN.Add(1)
			errKinds.Inc(fmt.Sprintf("http_%d_%s", resp.StatusCode, kind))
		}
		hAll.Record(lat)
		hist(kind).Record(lat)
	}

	profile.Drive(runCtx, start, src, cfg.MaxInFlight, fire, func(int, time.Time) { saturated.Add(1) })
	elapsed := time.Since(start)
	mu.Lock()
	clientPts = append(clientPts, Point{elapsed.Seconds(), float64(requests.Load())})
	mu.Unlock()
	cancel()
	bg.Wait()
	if cfg.OriginMetrics != "" {
		if snap, err := promscrape.Fetch(ctx, cfg.OriginMetrics); err == nil {
			originPts = append(originPts, Point{elapsed.Seconds(), snap.Sum("relay_requests_total", nil) - originBase})
		}
	}

	res := Results{
		Requests: requests.Load(), Errors: errorsN.Load(), Saturated: saturated.Load(), Bytes: bytesN.Load(),
		Status: status.Snapshot(), ErrorKinds: errKinds.Snapshot(), Cache: cache.Snapshot(),
		Latency: map[Kind]stats.Summary{}, All: hAll.Summarize(), ScheduleLag: hLag.Summarize(),
		ClientWindows: Rates(clientPts), OriginWindows: Rates(originPts),
	}
	if res.Requests > 0 {
		res.ErrorRate = float64(res.Errors) / float64(res.Requests+res.Saturated)
	}
	res.ClientRPS = float64(res.Requests) / elapsed.Seconds()
	byKind.Range(func(k, v any) bool { res.Latency[k.(Kind)] = v.(*stats.Histogram).Summarize(); return true })
	baseline := cfg.Baseline.Seconds()
	res.ClientGrowth = Growth(res.ClientWindows, baseline)
	if len(res.OriginWindows) > 0 {
		res.OriginGrowth = Growth(res.OriginWindows, baseline)
	}

	rep := &report.Report{Tool: "cdn", Started: start.UTC(), Duration: elapsed.Round(time.Millisecond).String(), Config: cfg, Results: res}
	ms := func(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }
	rep.Checks = append(rep.Checks,
		report.AtMost("error_rate", res.ErrorRate, cfg.MaxErrorRate, "", "BACKEND §7 99.9% availability"),
		report.AtMost("generator_saturated", float64(res.Saturated), 0, "", "load generator must not be the bottleneck (raise --max-in-flight)"),
	)
	media := stats.NewHistogram()
	for _, k := range []Kind{KindPart, KindSegment, KindInit} {
		if v, ok := byKind.Load(k); ok {
			media.Merge(v.(*stats.Histogram))
		}
	}
	if media.Count() > 0 {
		rep.Checks = append(rep.Checks,
			report.AtMost("media_p95", ms(media.Quantile(.95)), ms(cfg.MaxMediaP95), "ms", "part target 400 ms keeps air-to-ear p95 < 6 s"),
			report.AtMost("media_p99", ms(media.Quantile(.99)), ms(cfg.MaxMediaP99), "ms", "air-to-ear p95 < 6 s budget"),
		)
	}
	if v, ok := byKind.Load(KindPlaylist); ok {
		rep.Checks = append(rep.Checks, report.AtMost("playlist_p95", ms(v.(*stats.Histogram).Quantile(.95)), ms(cfg.MaxPlaylistP95), "ms", "BACKEND §7 p95 < 300 ms"))
	}
	blocking := stats.NewHistogram()
	for _, k := range []Kind{KindPlaylistBlock, KindPartHint} {
		if v, ok := byKind.Load(k); ok {
			blocking.Merge(v.(*stats.Histogram))
		}
	}
	if blocking.Count() > 0 {
		rep.Checks = append(rep.Checks, report.AtMost("blocking_p99", ms(blocking.Quantile(.99)), ms(cfg.MaxBlockingP99), "ms", "relay.md: hold at most 3 x target duration"))
	}
	if cfg.OriginMetrics != "" && len(res.OriginWindows) > 0 {
		rep.Checks = append(rep.Checks, report.AtMost("origin_growth", res.OriginGrowth, cfg.MaxOriginGrowth, "x", "ACCEPTANCE C8: origin rate stays flat (collapsing)"))
		rep.Notes = append(rep.Notes, fmt.Sprintf("client load grew %.1fx while origin requests grew %.1fx", res.ClientGrowth, res.OriginGrowth))
	} else {
		rep.Checks = append(rep.Checks, report.Skip("origin_growth", "pass --origin-metrics (relay :9112/metrics) to check request collapsing"))
	}
	if cache.Get("unknown") == res.Requests-res.Errors && res.Requests > 0 {
		rep.Notes = append(rep.Notes, "no CDN cache headers seen: this run probably hit the origin directly, so it measures the origin, not collapsing")
	}
	rep.Finalize()
	return rep, textResults(res), nil
}

func classifyErr(err error) string {
	s := err.Error()
	switch {
	case strings.Contains(s, "Timeout"), strings.Contains(s, "deadline"):
		return "timeout"
	case strings.Contains(s, "connection refused"):
		return "conn_refused"
	case strings.Contains(s, "reset"):
		return "conn_reset"
	case strings.Contains(s, "too many open files"):
		return "client_fd_limit"
	case strings.Contains(s, "EOF"):
		return "eof"
	}
	return "transport"
}

func synthURL(base, codec string, kind Kind, e LiveEdge) string {
	switch kind {
	case KindMaster:
		return base + "master.m3u8"
	case KindPlaylist:
		return base + codec + ".m3u8"
	case KindInit:
		return base + codec + "/init.mp4"
	case KindSegment:
		if e.LastSegment < 0 {
			return ""
		}
		return fmt.Sprintf("%s%s/%d.m4s", base, codec, e.LastSegment)
	case KindPart:
		m, p, ok := e.LastPublishedPart()
		if !ok {
			return ""
		}
		return fmt.Sprintf("%s%s/%d.%d.m4s", base, codec, m, p)
	case KindPartHint:
		if e.HintMSN < 0 {
			return ""
		}
		return fmt.Sprintf("%s%s/%d.%d.m4s", base, codec, e.HintMSN, e.HintPart)
	case KindPlaylistBlock:
		if e.HintMSN < 0 {
			return ""
		}
		return fmt.Sprintf("%s%s.m3u8?_HLS_msn=%d&_HLS_part=%d", base, codec, e.HintMSN, e.HintPart)
	}
	return ""
}

func textResults(r Results) string {
	var b strings.Builder
	fmt.Fprintf(&b, "requests %d  errors %d (%.4f%%)  saturated %d  avg %.0f req/s  bytes %d\n",
		r.Requests, r.Errors, r.ErrorRate*100, r.Saturated, r.ClientRPS, r.Bytes)
	fmt.Fprintf(&b, "all       p50 %.1fms  p95 %.1fms  p99 %.1fms  max %.1fms\n", r.All.P50MS, r.All.P95MS, r.All.P99MS, r.All.MaxMS)
	kinds := make([]string, 0, len(r.Latency))
	for k := range r.Latency {
		kinds = append(kinds, string(k))
	}
	sort.Strings(kinds)
	for _, k := range kinds {
		s := r.Latency[Kind(k)]
		fmt.Fprintf(&b, "%-15s n=%-9d p50 %.1fms  p95 %.1fms  p99 %.1fms\n", k, s.Count, s.P50MS, s.P95MS, s.P99MS)
	}
	fmt.Fprintf(&b, "status %v  cache %v\n", r.Status, r.Cache)
	if len(r.ErrorKinds) > 0 {
		fmt.Fprintf(&b, "error kinds %v\n", r.ErrorKinds)
	}
	fmt.Fprintf(&b, "schedule lag p99 %.1fms (generator health)\n", r.ScheduleLag.P99MS)
	return b.String()
}
