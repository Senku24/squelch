// Package wsload opens many WebSocket connections to the API gateway (contracts/websocket.md),
// subscribes each to a map area and/or feeds, and measures connect success, message rates,
// end-to-end delay of positions (receive time minus the message's t, minus the subscription's
// delay_seconds) and memory, then checks the result against the BACKEND SLOs.
package wsload

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/squelch/squelch/tools/loadtest/internal/promscrape"
	"github.com/squelch/squelch/tools/loadtest/internal/report"
	"github.com/squelch/squelch/tools/loadtest/internal/stats"
)

// TimeLayout is the contract's server timestamp: ISO-8601 UTC with milliseconds.
const TimeLayout = "2006-01-02T15:04:05.000Z07:00"

// Config drives one fan-out run.
type Config struct {
	APIURL      string        `json:"api_url"`          // http(s)://host[:port]; the WS URL is derived (/v1/ws)
	WSURL       string        `json:"ws_url,omitempty"` // override
	Conns       int           `json:"conns"`
	ConnectRate float64       `json:"connect_rate"` // new connections per second
	Hold        time.Duration `json:"hold"`         // how long every connection stays after the last one opened
	TokenFile   string        `json:"token_file,omitempty"`
	Sessions    int           `json:"sessions"` // tokens to mint via POST /v1/session when no token file
	Storefront  string        `json:"storefront"`
	BBoxes      [][4]float64  `json:"bboxes"`
	Feeds       []string      `json:"feeds,omitempty"`
	Aircraft    string        `json:"aircraft,omitempty"`
	PingEvery   time.Duration `json:"ping_every"`
	LocalAddrs  []string      `json:"local_addrs,omitempty"`
	DialTimeout time.Duration `json:"dial_timeout"`
	APIMetrics  string        `json:"api_metrics,omitempty"` // API :9113/metrics
	ScrapeEvery time.Duration `json:"scrape_every"`
	Seed        uint64        `json:"seed"`

	// Thresholds.
	MinConnectSuccess float64       `json:"min_connect_success"`
	MaxConnectP95     time.Duration `json:"max_connect_p95"`
	MaxPositionP95    time.Duration `json:"max_position_p95"`
	MaxPositionP99    time.Duration `json:"max_position_p99"`
	MinPositionRate   float64       `json:"min_position_rate"` // positions messages per bbox subscription per second
	MaxDropRate       float64       `json:"max_drop_rate"`     // unexpected disconnects / connected
}

// ParseBBox reads "w,s,e,n".
func ParseBBox(s string) ([4]float64, error) {
	var b [4]float64
	parts := strings.Split(s, ",")
	if len(parts) != 4 {
		return b, fmt.Errorf("bbox %q: want w,s,e,n", s)
	}
	for i, p := range parts {
		if _, err := fmt.Sscanf(strings.TrimSpace(p), "%g", &b[i]); err != nil {
			return b, fmt.Errorf("bbox %q: %w", s, err)
		}
	}
	if !(b[0] < b[2] && b[1] < b[3]) || b[2]-b[0] > 5 || b[3]-b[1] > 5 {
		return b, fmt.Errorf("bbox %q: need w<e, s<n and at most 5° per axis (contracts/websocket.md)", s)
	}
	return b, nil
}

// WSURLFrom derives ws(s)://host/v1/ws from the API base URL.
func WSURLFrom(api string) (string, error) {
	u, err := url.Parse(api)
	if err != nil {
		return "", err
	}
	switch u.Scheme {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	case "ws", "wss":
	default:
		return "", fmt.Errorf("api url %q: scheme must be http(s)", api)
	}
	u.Path = strings.TrimSuffix(u.Path, "/")
	u.Path = strings.TrimSuffix(u.Path, "/v1") + "/v1/ws"
	return u.String(), nil
}

// inbound is the union of server message fields the load test reads.
type inbound struct {
	Type         string            `json:"type"`
	SubID        string            `json:"sub_id"`
	Channel      string            `json:"channel"`
	DelaySeconds float64           `json:"delay_seconds"`
	T            json.RawMessage   `json:"t"`
	Aircraft     []json.RawMessage `json:"aircraft"`
	Code         string            `json:"code"`
	Feature      string            `json:"feature"`
}

// PositionDelay is the end-to-end age of a positions snapshot at receipt, net of the
// subscription's deliberate delay.
func PositionDelay(recv time.Time, t string, delaySeconds float64) (time.Duration, error) {
	ts, err := time.Parse(TimeLayout, t)
	if err != nil {
		ts, err = time.Parse(time.RFC3339Nano, t)
		if err != nil {
			return 0, err
		}
	}
	return recv.Sub(ts) - time.Duration(delaySeconds*float64(time.Second)), nil
}

// Results is the measured outcome.
type Results struct {
	Target           int               `json:"target_conns"`
	Attempted        uint64            `json:"attempted"`
	Connected        uint64            `json:"connected"`
	ConnectFailed    uint64            `json:"connect_failed"`
	ConnectSuccess   float64           `json:"connect_success"`
	PeakOpen         int64             `json:"peak_open"`
	Dropped          uint64            `json:"unexpected_disconnects"`
	DropRate         float64           `json:"drop_rate"`
	ConnectErrors    map[string]uint64 `json:"connect_errors"`
	ServerErrors     map[string]uint64 `json:"server_error_codes"`
	Messages         map[string]uint64 `json:"messages_by_type"`
	MessagesPerSec   float64           `json:"messages_per_sec"`
	PositionRate     float64           `json:"positions_per_sub_per_sec"`
	AircraftPerMsg   float64           `json:"aircraft_per_positions_msg"`
	Connect          stats.Summary     `json:"connect_latency"`
	Subscribe        stats.Summary     `json:"subscribe_latency"`
	PositionDelay    stats.Summary     `json:"position_delay"`
	Pong             stats.Summary     `json:"pong_rtt"`
	ClientHeapPeakMB float64           `json:"client_heap_peak_mb"`
	ClientSysMB      float64           `json:"client_sys_mb"`
	Server           *ServerStats      `json:"server,omitempty"`
}

// ServerStats are deltas from the API's own /metrics.
type ServerStats struct {
	PeakWSConnections float64            `json:"peak_ws_connections"`
	RSSBeforeMB       float64            `json:"rss_before_mb"`
	RSSPeakMB         float64            `json:"rss_peak_mb"`
	KBPerConn         float64            `json:"kb_per_conn"`
	DroppedByType     map[string]float64 `json:"ws_messages_dropped_by_type"`
	SentByType        map[string]float64 `json:"ws_messages_sent_by_type"`
	SlowClientCloses  float64            `json:"slow_client_closes"`
	ShedOrderOK       bool               `json:"shed_order_ok"`
}

type collector struct {
	attempted, connected, failed, dropped atomic.Uint64
	open, peak                            atomic.Int64
	connectH, subH, posH, pongH           *stats.Histogram
	connErr, srvErr, msgs                 *stats.Counter
	aircraft                              atomic.Uint64
	subSeconds                            atomic.Int64 // bbox-subscription milliseconds accumulated
}

func newCollector() *collector {
	return &collector{
		connectH: stats.NewHistogram(), subH: stats.NewHistogram(), posH: stats.NewHistogram(), pongH: stats.NewHistogram(),
		connErr: stats.NewCounter(), srvErr: stats.NewCounter(), msgs: stats.NewCounter(),
	}
}

// LoadTokens reads one token per line (blank lines and # comments ignored).
func LoadTokens(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		if l != "" && !strings.HasPrefix(l, "#") {
			out = append(out, l)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s: no tokens", path)
	}
	return out, sc.Err()
}

// MintTokens creates n anonymous sessions (POST /v1/session) with bounded concurrency.
func MintTokens(ctx context.Context, api, storefront string, n, concurrency int, seed uint64) ([]string, error) {
	api = strings.TrimSuffix(api, "/")
	if !strings.HasSuffix(api, "/v1") {
		api += "/v1"
	}
	tokens := make([]string, n)
	errs := stats.NewCounter()
	var wg sync.WaitGroup
	sem := make(chan struct{}, concurrency)
	client := &http.Client{Timeout: 15 * time.Second}
	for i := 0; i < n; i++ {
		wg.Add(1)
		sem <- struct{}{}
		go func(i int) {
			defer wg.Done()
			defer func() { <-sem }()
			body, _ := json.Marshal(map[string]string{
				"device_id":  fmt.Sprintf("loadtest-%016x-%06d", seed, i),
				"storefront": storefront,
			})
			for attempt := 0; attempt < 5; attempt++ {
				req, _ := http.NewRequestWithContext(ctx, http.MethodPost, api+"/session", bytes.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				resp, err := client.Do(req)
				if err != nil {
					errs.Inc("transport")
					time.Sleep(time.Duration(200*(attempt+1)) * time.Millisecond)
					continue
				}
				var s struct {
					AccessToken string `json:"access_token"`
				}
				derr := json.NewDecoder(resp.Body).Decode(&s)
				resp.Body.Close()
				if resp.StatusCode == http.StatusTooManyRequests {
					errs.Inc("http_429")
					time.Sleep(time.Duration(500*(attempt+1)) * time.Millisecond)
					continue
				}
				if resp.StatusCode != http.StatusOK || derr != nil || s.AccessToken == "" {
					errs.Inc(fmt.Sprintf("http_%d", resp.StatusCode))
					return
				}
				tokens[i] = s.AccessToken
				return
			}
		}(i)
	}
	wg.Wait()
	out := tokens[:0]
	for _, t := range tokens {
		if t != "" {
			out = append(out, t)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("minted no session tokens (errors %v)", errs.Snapshot())
	}
	return out, nil
}

func httpClientFor(local string, timeout time.Duration) *http.Client {
	d := &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}
	if local != "" {
		d.LocalAddr = &net.TCPAddr{IP: net.ParseIP(local)}
	}
	return &http.Client{Transport: &http.Transport{DialContext: d.DialContext, Proxy: http.ProxyFromEnvironment, TLSHandshakeTimeout: timeout}}
}

func classify(err error) string {
	s := err.Error()
	switch {
	case strings.Contains(s, "401"):
		return "http_401"
	case strings.Contains(s, "429"):
		return "http_429"
	case strings.Contains(s, "503"):
		return "http_503"
	case strings.Contains(s, "too many open files"):
		return "client_fd_limit"
	case strings.Contains(s, "can't assign requested address"), strings.Contains(s, "cannot assign requested address"):
		return "client_ephemeral_ports"
	case strings.Contains(s, "connection refused"):
		return "conn_refused"
	case strings.Contains(s, "deadline"), strings.Contains(s, "timeout"):
		return "timeout"
	case strings.Contains(s, "reset"):
		return "conn_reset"
	}
	return "other"
}

// Run executes the fan-out test.
func Run(ctx context.Context, cfg Config, tokens []string) (*report.Report, string, error) {
	wsURL := cfg.WSURL
	if wsURL == "" {
		var err error
		if wsURL, err = WSURLFrom(cfg.APIURL); err != nil {
			return nil, "", err
		}
	}
	clients := []*http.Client{httpClientFor("", cfg.DialTimeout)}
	if len(cfg.LocalAddrs) > 0 {
		clients = clients[:0]
		for _, a := range cfg.LocalAddrs {
			clients = append(clients, httpClientFor(a, cfg.DialTimeout))
		}
	}
	col := newCollector()
	start := time.Now()
	runCtx, stopAll := context.WithCancel(ctx)
	defer stopAll()
	var shuttingDown atomic.Bool

	// Server metrics: before, then periodic peaks.
	var server *ServerStats
	var srvBefore promscrape.Snapshot
	if cfg.APIMetrics != "" {
		if snap, err := promscrape.Fetch(ctx, cfg.APIMetrics); err == nil {
			srvBefore = snap
			server = &ServerStats{RSSBeforeMB: snap.Sum("process_resident_memory_bytes", nil) / 1e6}
			server.RSSPeakMB = server.RSSBeforeMB
		}
	}
	var heapPeak atomic.Uint64
	var bg sync.WaitGroup
	bg.Add(1)
	go func() {
		defer bg.Done()
		t := time.NewTicker(cfg.ScrapeEvery)
		defer t.Stop()
		for {
			var ms runtime.MemStats
			runtime.ReadMemStats(&ms)
			if ms.HeapInuse > heapPeak.Load() {
				heapPeak.Store(ms.HeapInuse)
			}
			if server != nil {
				if snap, err := promscrape.Fetch(runCtx, cfg.APIMetrics); err == nil {
					if v := snap.Sum("ws_connections", nil); v > server.PeakWSConnections {
						server.PeakWSConnections = v
					}
					if v := snap.Sum("process_resident_memory_bytes", nil) / 1e6; v > server.RSSPeakMB {
						server.RSSPeakMB = v
					}
				}
			}
			select {
			case <-runCtx.Done():
				return
			case <-t.C:
			}
		}
	}()

	// Ramp connections open-loop at ConnectRate; every connection lives until the hold ends.
	rampDur := time.Duration(float64(cfg.Conns) / cfg.ConnectRate * float64(time.Second))
	holdUntil := start.Add(rampDur + cfg.Hold)
	var wg sync.WaitGroup
	rng := rand.New(rand.NewPCG(cfg.Seed, cfg.Seed+1))
	for i := 0; i < cfg.Conns; i++ {
		at := start.Add(time.Duration(float64(i) / cfg.ConnectRate * float64(time.Second)))
		if d := time.Until(at); d > 0 {
			select {
			case <-ctx.Done():
				i = cfg.Conns
				continue
			case <-time.After(d):
			}
		}
		wg.Add(1)
		tok := tokens[i%len(tokens)]
		hc := clients[i%len(clients)]
		bbox := [4]float64{}
		hasBBox := len(cfg.BBoxes) > 0
		if hasBBox {
			bbox = cfg.BBoxes[rng.IntN(len(cfg.BBoxes))]
		}
		go func() {
			defer wg.Done()
			runConn(runCtx, cfg, col, hc, wsURL, tok, hasBBox, bbox, holdUntil, &shuttingDown)
		}()
	}
	// Wait for the hold to end, then close everything.
	select {
	case <-ctx.Done():
	case <-time.After(time.Until(holdUntil)):
	}
	shuttingDown.Store(true)
	stopAll()
	wg.Wait()
	bg.Wait()
	elapsed := time.Since(start)

	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	res := Results{
		Target: cfg.Conns, Attempted: col.attempted.Load(), Connected: col.connected.Load(), ConnectFailed: col.failed.Load(),
		PeakOpen: col.peak.Load(), Dropped: col.dropped.Load(),
		ConnectErrors: col.connErr.Snapshot(), ServerErrors: col.srvErr.Snapshot(), Messages: col.msgs.Snapshot(),
		Connect: col.connectH.Summarize(), Subscribe: col.subH.Summarize(), PositionDelay: col.posH.Summarize(), Pong: col.pongH.Summarize(),
		ClientHeapPeakMB: float64(heapPeak.Load()) / 1e6, ClientSysMB: float64(ms.Sys) / 1e6,
	}
	if res.Attempted > 0 {
		res.ConnectSuccess = float64(res.Connected) / float64(res.Attempted)
	}
	if res.Connected > 0 {
		res.DropRate = float64(res.Dropped) / float64(res.Connected)
	}
	res.MessagesPerSec = float64(col.msgs.Total()) / elapsed.Seconds()
	posMsgs := col.msgs.Get("positions")
	if s := float64(col.subSeconds.Load()) / 1000; s > 0 {
		res.PositionRate = float64(posMsgs) / s
	}
	if posMsgs > 0 {
		res.AircraftPerMsg = float64(col.aircraft.Load()) / float64(posMsgs)
	}
	if server != nil {
		if after, err := promscrape.Fetch(ctx, cfg.APIMetrics); err == nil {
			server.DroppedByType = diffBy(srvBefore, after, "ws_messages_dropped_total", "type")
			server.SentByType = diffBy(srvBefore, after, "ws_messages_sent_total", "type")
			server.SlowClientCloses = after.Sum("ws_slow_client_closes_total", nil) - srvBefore.Sum("ws_slow_client_closes_total", nil)
		}
		if server.PeakWSConnections > 0 {
			server.KBPerConn = (server.RSSPeakMB - server.RSSBeforeMB) * 1000 / server.PeakWSConnections
		}
		server.ShedOrderOK = ShedOrderOK(server.DroppedByType, server.SentByType)
		res.Server = server
	}

	rep := &report.Report{Tool: "ws", Started: start.UTC(), Duration: elapsed.Round(time.Millisecond).String(), Config: cfg, Results: res}
	ms2 := func(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }
	rep.Checks = append(rep.Checks,
		report.AtLeast("connect_success", res.ConnectSuccess, cfg.MinConnectSuccess, "", "BACKEND §7 99.9% API success"),
		report.AtMost("connect_p95", res.Connect.P95MS, ms2(cfg.MaxConnectP95), "ms", "pre-scaled WS tier (BACKEND §4 viral spike)"),
		report.AtMost("unexpected_disconnects", res.DropRate, cfg.MaxDropRate, "", "connections must survive the hold"),
	)
	if len(cfg.BBoxes) > 0 {
		rep.Checks = append(rep.Checks,
			report.AtLeast("positions_rate", res.PositionRate, cfg.MinPositionRate, "/s", "websocket.md: 1 positions message per second per bbox"),
			report.AtMost("position_delay_p95", res.PositionDelay.P95MS, ms2(cfg.MaxPositionP95), "ms", "map keeps pace with audio (air-to-ear p95 < 6 s)"),
			report.AtMost("position_delay_p99", res.PositionDelay.P99MS, ms2(cfg.MaxPositionP99), "ms", "map keeps pace with audio"),
		)
	}
	if server != nil {
		c := report.Check{Name: "shed_order", Observed: b2f(server.ShedOrderOK), Op: ">=", Threshold: 1, Pass: server.ShedOrderOK, Source: "ACCEPTANCE C8: shed captions before positions"}
		rep.Checks = append(rep.Checks, c)
	} else {
		rep.Checks = append(rep.Checks, report.Skip("shed_order", "pass --api-metrics (API :9113/metrics) to check shedding and server memory"))
	}
	if res.ConnectErrors["client_ephemeral_ports"] > 0 || res.ConnectErrors["client_fd_limit"] > 0 {
		rep.Notes = append(rep.Notes, "client-side limits hit (file descriptors or ephemeral ports): raise ulimit -n, add --local-addr, or spread the run over more generator hosts")
	}
	rep.Finalize()
	return rep, textResults(res), nil
}

func b2f(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

func diffBy(before, after promscrape.Snapshot, name, label string) map[string]float64 {
	a := after.SumBy(name, label)
	b := before.SumBy(name, label)
	out := map[string]float64{}
	for k, v := range a {
		out[k] = v - b[k]
	}
	return out
}

// ShedOrderOK checks ACCEPTANCE C8's order: captions are shed before positions. It fails
// only if positions were dropped while captions were being sent and none were dropped.
func ShedOrderOK(dropped, sent map[string]float64) bool {
	if dropped["positions"] <= 0 {
		return true
	}
	if sent["caption"] <= 0 {
		return true // no caption traffic in this run: nothing to shed first
	}
	return dropped["caption"] > 0
}

func runConn(ctx context.Context, cfg Config, col *collector, hc *http.Client, wsURL, token string, hasBBox bool, bbox [4]float64, holdUntil time.Time, shutting *atomic.Bool) {
	col.attempted.Add(1)
	dialCtx, cancel := context.WithTimeout(ctx, cfg.DialTimeout)
	t0 := time.Now()
	c, resp, err := websocket.Dial(dialCtx, wsURL+"?token="+url.QueryEscape(token), &websocket.DialOptions{HTTPClient: hc})
	cancel()
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		col.failed.Add(1)
		kind := classify(err)
		if resp != nil && kind == "other" {
			kind = fmt.Sprintf("http_%d", resp.StatusCode)
		}
		col.connErr.Inc(kind)
		return
	}
	col.connectH.Record(time.Since(t0))
	col.connected.Add(1)
	if n := col.open.Add(1); n > col.peak.Load() {
		col.peak.Store(n) // racy max is fine for reporting
	}
	defer col.open.Add(-1)
	c.SetReadLimit(4 << 20)
	defer c.CloseNow()

	var writeMu sync.Mutex
	send := func(v any) error {
		b, _ := json.Marshal(v)
		wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		writeMu.Lock()
		defer writeMu.Unlock()
		return c.Write(wctx, websocket.MessageText, b)
	}

	subSent := time.Now()
	if hasBBox {
		_ = send(map[string]any{"type": "subscribe", "channel": "bbox", "bbox": bbox})
	}
	for _, f := range cfg.Feeds {
		_ = send(map[string]any{"type": "subscribe", "channel": "feed", "feed_id": f})
	}
	if cfg.Aircraft != "" {
		_ = send(map[string]any{"type": "subscribe", "channel": "aircraft", "icao24": cfg.Aircraft})
	}

	// Pinger: every PingEvery send {type:ping, t:<unix ms>}; RTT from the echoed t.
	pingCtx, stopPing := context.WithCancel(ctx)
	defer stopPing()
	go func() {
		jitter := time.Duration(rand.Int64N(int64(cfg.PingEvery)))
		tk := time.NewTimer(jitter)
		defer tk.Stop()
		for {
			select {
			case <-pingCtx.Done():
				return
			case <-tk.C:
				_ = send(map[string]any{"type": "ping", "t": time.Now().UnixMilli()})
				tk.Reset(cfg.PingEvery)
			}
		}
	}()

	delays := map[string]float64{} // sub_id → delay_seconds
	bboxSubs := map[string]bool{}
	var bboxSince time.Time
	defer func() {
		if !bboxSince.IsZero() {
			col.subSeconds.Add(time.Since(bboxSince).Milliseconds())
		}
	}()
	for {
		_, data, err := c.Read(ctx)
		if err != nil {
			if !shutting.Load() && ctx.Err() == nil && time.Now().Before(holdUntil) {
				col.dropped.Add(1)
				var ce websocket.CloseError
				if errors.As(err, &ce) {
					col.srvErr.Inc(fmt.Sprintf("close_%d", ce.Code))
				} else {
					col.srvErr.Inc("read_" + classify(err))
				}
			}
			return
		}
		recv := time.Now()
		var m inbound
		if json.Unmarshal(data, &m) != nil {
			col.msgs.Inc("unparsable")
			continue
		}
		col.msgs.Inc(m.Type)
		switch m.Type {
		case "subscribed":
			col.subH.Record(recv.Sub(subSent))
			delays[m.SubID] = m.DelaySeconds
			if m.Channel == "bbox" {
				bboxSubs[m.SubID] = true
				if bboxSince.IsZero() {
					bboxSince = recv
				}
			}
		case "positions":
			var ts string
			if json.Unmarshal(m.T, &ts) == nil {
				if d, err := PositionDelay(recv, ts, delays[m.SubID]); err == nil {
					col.posH.Record(d)
				}
			}
			col.aircraft.Add(uint64(len(m.Aircraft)))
		case "pong":
			var t int64
			if json.Unmarshal(m.T, &t) == nil && t > 0 {
				col.pongH.Record(recv.Sub(time.UnixMilli(t)))
			}
		case "error":
			col.srvErr.Inc(m.Code)
		}
	}
}

func textResults(r Results) string {
	var b strings.Builder
	fmt.Fprintf(&b, "connections: target %d  attempted %d  connected %d (%.3f%%)  peak open %d  unexpected disconnects %d\n",
		r.Target, r.Attempted, r.Connected, r.ConnectSuccess*100, r.PeakOpen, r.Dropped)
	fmt.Fprintf(&b, "connect   p50 %.0fms p95 %.0fms p99 %.0fms\n", r.Connect.P50MS, r.Connect.P95MS, r.Connect.P99MS)
	fmt.Fprintf(&b, "subscribe p50 %.0fms p95 %.0fms\n", r.Subscribe.P50MS, r.Subscribe.P95MS)
	fmt.Fprintf(&b, "positions delay p50 %.0fms p95 %.0fms p99 %.0fms  (%.2f msg/s per bbox sub, %.1f aircraft/msg)\n",
		r.PositionDelay.P50MS, r.PositionDelay.P95MS, r.PositionDelay.P99MS, r.PositionRate, r.AircraftPerMsg)
	fmt.Fprintf(&b, "pong rtt p50 %.0fms p95 %.0fms\n", r.Pong.P50MS, r.Pong.P95MS)
	keys := make([]string, 0, len(r.Messages))
	for k := range r.Messages {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	fmt.Fprintf(&b, "messages %.0f/s:", r.MessagesPerSec)
	for _, k := range keys {
		fmt.Fprintf(&b, " %s=%d", k, r.Messages[k])
	}
	fmt.Fprintln(&b)
	if len(r.ConnectErrors) > 0 {
		fmt.Fprintf(&b, "connect errors %v\n", r.ConnectErrors)
	}
	if len(r.ServerErrors) > 0 {
		fmt.Fprintf(&b, "server errors/closes %v\n", r.ServerErrors)
	}
	fmt.Fprintf(&b, "client heap peak %.0f MB (sys %.0f MB)\n", r.ClientHeapPeakMB, r.ClientSysMB)
	if s := r.Server; s != nil {
		fmt.Fprintf(&b, "server: peak ws_connections %.0f  rss %.0f→%.0f MB (%.1f KB/conn)  slow closes %.0f\n",
			s.PeakWSConnections, s.RSSBeforeMB, s.RSSPeakMB, s.KBPerConn, s.SlowClientCloses)
		fmt.Fprintf(&b, "server dropped by type %v  shed order ok %v\n", s.DroppedByType, s.ShedOrderOK)
	}
	return b.String()
}
