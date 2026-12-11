package ws

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/prometheus/client_golang/prometheus/testutil"
	dto "github.com/prometheus/client_model/go"

	contracts "github.com/squelch/squelch/packages/contracts/go"
	"github.com/squelch/squelch/services/api/internal/auth"
	"github.com/squelch/squelch/services/api/internal/httpapi"
	"github.com/squelch/squelch/services/api/internal/positions"
	"github.com/squelch/squelch/services/api/internal/store"
)

const (
	homeFeed     = "30000000-0000-7000-8000-000000000001" // SFO Tower (seed)
	otherFeed    = "30000000-0000-7000-8000-000000000006"
	pendingFeed  = "30000000-0000-7000-8000-000000000010"
	disabledFeed = "30000000-0000-7000-8000-000000000099"
)

var (
	sfoBbox = []float64{-123, 37, -122, 38}
	jfkBbox = []float64{-74.5, 40, -73, 41}
)

// fakeStore answers the gateway's Postgres reads.
type fakeStore struct {
	mu      sync.Mutex
	premium bool
	deleted bool
	err     error
}

func (f *fakeStore) set(fn func(*fakeStore)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

func (f *fakeStore) TierFor(context.Context, string) (store.Tier, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return store.Tier{Premium: f.premium}, f.err
}

func (f *fakeStore) Home(context.Context, string) (store.Home, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.deleted {
		return store.Home{}, store.ErrNotFound
	}
	h := homeFeed
	return store.Home{FeedID: &h, Lat: 37.6213, Lon: -122.3790, HasPoint: true}, f.err
}

func (f *fakeStore) FeedLegalStatus(_ context.Context, id string) (string, error) {
	switch id {
	case homeFeed, otherFeed:
		return "live", nil
	case pendingFeed:
		return "pending_legal", nil
	case disabledFeed:
		return "disabled", nil
	}
	return "", store.ErrNotFound
}

// chanSource is a positions.Source fed by the test (no Kafka).
type chanSource chan contracts.TopicPositionFused

func (s chanSource) Run(ctx context.Context, sink func(contracts.TopicPositionFused)) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case m := <-s:
			sink(m)
		}
	}
}

type harness struct {
	t      *testing.T
	st     *fakeStore
	buf    *positions.Buffer
	src    chanSource
	tokens *auth.Tokens
	srv    *httptest.Server
}

func newHarness(t *testing.T, tick time.Duration) *harness {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	h := &harness{t: t, st: &fakeStore{}, src: make(chanSource, 256),
		tokens: auth.NewTokens(strings.Repeat("k", 32), "", time.Minute)}
	h.buf = positions.NewBuffer(positions.Options{Keep: 100 * time.Second})
	h.buf.SetBlocked(map[string]bool{"a81c3e": true})
	hub := New(Config{Tick: tick}, h.tokens, h.st, h.buf, nil)
	// Mounted through the real API router: exercises the auth bypass and the hijackable writer.
	api := httpapi.New(httpapi.Deps{Tokens: h.tokens, WS: hub})
	h.srv = httptest.NewServer(api.Handler())
	var wg sync.WaitGroup
	wg.Go(func() { hub.Run(ctx) })
	wg.Go(func() { _ = h.src.Run(ctx, func(m contracts.TopicPositionFused) { h.buf.Ingest(m) }) })
	t.Cleanup(func() { cancel(); wg.Wait(); h.srv.Close() })
	return h
}

func (h *harness) token(user string) string {
	tok, err := h.tokens.Mint(user, auth.Claims{Tier: "free", Market: "US", Edition: "US"})
	if err != nil {
		h.t.Fatal(err)
	}
	return tok
}

func (h *harness) wsURL() string { return "ws" + strings.TrimPrefix(h.srv.URL, "http") + "/v1/ws" }

func (h *harness) dial(user string) *websocket.Conn {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, h.wsURL()+"?token="+h.token(user), nil)
	if err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(func() { _ = c.CloseNow() })
	return c
}

// feed injects one fused position per second for icao from now-back to now.
func (h *harness) feed(icao string, lat, lon float64, back time.Duration) {
	now := time.Now()
	for d := back; d >= 0; d -= time.Second {
		h.src <- contracts.TopicPositionFused{SchemaVersion: 1, Icao24: icao, Ts: now.Add(-d), Lat: lat, Lon: lon, Phase: "approach"}
	}
}

func send(t *testing.T, c *websocket.Conn, v any) {
	t.Helper()
	b, _ := json.Marshal(v)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := c.Write(ctx, websocket.MessageText, b); err != nil {
		t.Fatal(err)
	}
}

type msg struct {
	raw  []byte
	Type string `json:"type"`
	Code string `json:"code"`
}

func read(t *testing.T, c *websocket.Conn, timeout time.Duration) msg {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	_, b, err := c.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	var m msg
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	m.raw = b
	return m
}

// readType skips positions frames until a message of typ arrives.
func readType(t *testing.T, c *websocket.Conn, typ string) msg {
	t.Helper()
	for i := 0; i < 50; i++ {
		if m := read(t, c, 3*time.Second); m.Type == typ {
			return m
		} else if m.Type != "positions" {
			t.Fatalf("want %s, got %s", typ, m.raw)
		}
	}
	t.Fatalf("no %s message", typ)
	return msg{}
}

func subscribed(t *testing.T, c *websocket.Conn) contracts.WsSubscribed {
	t.Helper()
	var s contracts.WsSubscribed
	if err := json.Unmarshal(readType(t, c, "subscribed").raw, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestPositionsBboxFreeDelayed(t *testing.T) {
	h := newHarness(t, time.Second)
	h.feed("a4c2f1", 37.6, -122.4, 90*time.Second) // SFO area: outside the subscribed bbox
	h.feed("a37b8e", 40.6, -73.8, 90*time.Second)  // inside the JFK bbox
	h.feed("a81c3e", 40.7, -73.9, 90*time.Second)  // blocked (LADD), inside the JFK bbox
	c := h.dial("free-user")

	send(t, c, map[string]any{"type": "subscribe", "channel": "bbox", "bbox": jfkBbox})
	s := subscribed(t, c)
	if s.Channel != "bbox" || s.DelaySeconds != 60 || s.SubID == "" {
		t.Fatalf("subscribed = %+v, want bbox with delay 60 (free, far from home)", s)
	}
	var arrivals []time.Time
	for len(arrivals) < 3 {
		m := read(t, c, 3*time.Second)
		if m.Type != "positions" {
			t.Fatalf("unexpected %s", m.raw)
		}
		arrivals = append(arrivals, time.Now())
		if strings.Contains(string(m.raw), "a81c3e") {
			t.Fatalf("blocked aircraft sent: %s", m.raw)
		}
		var p contracts.WsPositions // the contract shape decodes
		if err := json.Unmarshal(m.raw, &p); err != nil {
			t.Fatal(err)
		}
		if p.SubID != s.SubID || len(p.Aircraft) != 1 || p.Aircraft[0].Icao24 != "a37b8e" {
			t.Fatalf("positions = %s, want only a37b8e", m.raw)
		}
		if lag := time.Since(p.T); lag < 59*time.Second || lag > 63*time.Second {
			t.Fatalf("free view t is %v behind, want ~60 s", lag)
		}
		if !strings.Contains(string(m.raw), `.`) || !strings.HasSuffix(p.T.Format(TimeLayout), "Z") {
			t.Fatalf("t not ISO-8601 UTC with ms: %s", m.raw)
		}
	}
	for i := 1; i < len(arrivals); i++ {
		if gap := arrivals[i].Sub(arrivals[i-1]); gap < 600*time.Millisecond || gap > 1500*time.Millisecond {
			t.Fatalf("positions interval %v, want ~1 s", gap)
		}
	}
}

func TestDelaysAtSubscribe(t *testing.T) {
	h := newHarness(t, 50*time.Millisecond)
	c := h.dial("u1")
	for _, tc := range []struct {
		sub  map[string]any
		want int
	}{
		{map[string]any{"type": "subscribe", "channel": "bbox", "bbox": sfoBbox}, 0}, // free near home: real time
		{map[string]any{"type": "subscribe", "channel": "aircraft", "icao24": "a4c2f1"}, 60},
		{map[string]any{"type": "subscribe", "channel": "feed", "feed_id": homeFeed}, 0},
		{map[string]any{"type": "subscribe", "channel": "feed", "feed_id": otherFeed}, 60},
	} {
		send(t, c, tc.sub)
		if s := subscribed(t, c); s.DelaySeconds != tc.want {
			t.Fatalf("%v: delay %d, want %d", tc.sub, s.DelaySeconds, tc.want)
		}
	}
	// Tier is re-read at each subscribe: premium now.
	h.st.set(func(f *fakeStore) { f.premium = true })
	c2 := h.dial("u2")
	send(t, c2, map[string]any{"type": "subscribe", "channel": "bbox", "bbox": jfkBbox})
	if s := subscribed(t, c2); s.DelaySeconds != 0 {
		t.Fatalf("premium delay %d", s.DelaySeconds)
	}
	send(t, c2, map[string]any{"type": "subscribe", "channel": "aircraft", "icao24": "a37b8e"})
	if s := subscribed(t, c2); s.DelaySeconds != 0 {
		t.Fatalf("premium aircraft delay %d", s.DelaySeconds)
	}
}

func TestAircraftChannelLive(t *testing.T) {
	h := newHarness(t, 50*time.Millisecond)
	h.st.set(func(f *fakeStore) { f.premium = true })
	h.feed("a4c2f1", 37.6, -122.4, 5*time.Second)
	h.feed("a37b8e", 40.6, -73.8, 5*time.Second)
	c := h.dial("u")
	send(t, c, map[string]any{"type": "subscribe", "channel": "aircraft", "icao24": "a4c2f1"})
	subscribed(t, c)
	var p contracts.WsPositions
	if err := json.Unmarshal(readType(t, c, "positions").raw, &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Aircraft) != 1 || p.Aircraft[0].Icao24 != "a4c2f1" || p.Aircraft[0].Lat != 37.6 {
		t.Fatalf("aircraft channel = %+v", p)
	}
}

func TestUnauthorizedUpgrade(t *testing.T) {
	h := newHarness(t, time.Second)
	for name, u := range map[string]string{"missing": h.wsURL(), "invalid": h.wsURL() + "?token=nope"} {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, res, err := websocket.Dial(ctx, u, nil)
		cancel()
		if err == nil || res == nil || res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s token: err=%v res=%v, want 401", name, err, res)
		}
		if ct := res.Header.Get("Content-Type"); ct != "application/problem+json" {
			t.Fatalf("%s token: content-type %q", name, ct)
		}
	}
	// Authorization header works too.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, h.wsURL(), &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + h.token("u")}}})
	if err != nil {
		t.Fatal(err)
	}
	_ = c.CloseNow()
}

func TestPingErrorsAndLimits(t *testing.T) {
	h := newHarness(t, time.Hour) // no positions frames in the way
	c := h.dial("u")
	send(t, c, map[string]any{"type": "ping", "t": 1765450000123})
	if m := read(t, c, 2*time.Second); m.Type != "pong" || !strings.Contains(string(m.raw), `"t":1765450000123`) {
		t.Fatalf("pong = %s", m.raw)
	}
	expectErr := func(v any, code string) {
		t.Helper()
		if v != nil {
			send(t, c, v)
		}
		if m := read(t, c, 2*time.Second); m.Type != "error" || m.Code != code {
			t.Fatalf("%v: got %s, want error %s", v, m.raw, code)
		}
	}
	expectErr(map[string]any{"type": "subscribe", "channel": "bbox", "bbox": []float64{-123, 37, -117, 38}}, CodeInvalidBbox)
	expectErr(map[string]any{"type": "subscribe", "channel": "bbox", "bbox": []float64{-122, 37, -123, 38}}, CodeInvalidBbox)
	expectErr(map[string]any{"type": "subscribe", "channel": "weather"}, CodeUnsupportedChannel)
	expectErr(map[string]any{"type": "subscribe", "channel": "aircraft", "icao24": "A4C2F1"}, CodeInvalidMessage)
	expectErr(map[string]any{"type": "subscribe", "channel": "feed", "feed_id": pendingFeed}, CodeInvalidMessage)
	expectErr(map[string]any{"type": "subscribe", "channel": "feed", "feed_id": disabledFeed}, CodeInvalidMessage)
	expectErr(map[string]any{"type": "subscribe", "channel": "feed", "feed_id": "not-a-uuid"}, CodeInvalidMessage)
	expectErr(map[string]any{"type": "unsubscribe", "sub_id": "s999"}, CodeUnknownSubscription)
	expectErr(map[string]any{"type": "bogus"}, CodeInvalidMessage)
	send(t, c, "not an object")
	expectErr(nil, CodeInvalidMessage)

	// Limits: 1 bbox, 1 aircraft, 3 feed.
	send(t, c, map[string]any{"type": "subscribe", "channel": "bbox", "bbox": sfoBbox})
	bbox := subscribed(t, c)
	expectErr(map[string]any{"type": "subscribe", "channel": "bbox", "bbox": jfkBbox}, CodeTooManySubscriptions)
	send(t, c, map[string]any{"type": "subscribe", "channel": "aircraft", "icao24": "a4c2f1"})
	subscribed(t, c)
	expectErr(map[string]any{"type": "subscribe", "channel": "aircraft", "icao24": "a37b8e"}, CodeTooManySubscriptions)
	for _, f := range []string{homeFeed, otherFeed, homeFeed} {
		send(t, c, map[string]any{"type": "subscribe", "channel": "feed", "feed_id": f})
		subscribed(t, c)
	}
	expectErr(map[string]any{"type": "subscribe", "channel": "feed", "feed_id": otherFeed}, CodeTooManySubscriptions)
	// Unsubscribe frees the slot.
	send(t, c, map[string]any{"type": "unsubscribe", "sub_id": bbox.SubID})
	send(t, c, map[string]any{"type": "subscribe", "channel": "bbox", "bbox": jfkBbox})
	subscribed(t, c)

	// Without an AutoSwitch engine follow is refused; player_report is accepted silently.
	samples := func() uint64 {
		var m dto.Metric
		_ = mA2E.Write(&m)
		return m.GetHistogram().GetSampleCount()
	}
	before := samples()
	expectErr(map[string]any{"type": "follow", "icao24": "a4c2f1"}, CodeUnsupportedChannel)
	send(t, c, map[string]any{"type": "player_report", "feed_id": homeFeed, "latency_ms": 2500, "rendition": "rt"})
	send(t, c, map[string]any{"type": "ping", "t": 7})
	if m := read(t, c, 2*time.Second); m.Type != "pong" {
		t.Fatalf("after silent messages got %s", m.raw)
	}
	if samples() != before+1 {
		t.Fatal("player_report not observed in air_to_ear_seconds")
	}
}

func TestDeletedAccountAndStoreFailure(t *testing.T) {
	h := newHarness(t, time.Hour)
	h.st.set(func(f *fakeStore) { f.deleted = true })
	c := h.dial("gone")
	send(t, c, map[string]any{"type": "subscribe", "channel": "bbox", "bbox": sfoBbox})
	if m := read(t, c, 2*time.Second); m.Code != CodeUnauthorized {
		t.Fatalf("got %s", m.raw)
	}
	h.st.set(func(f *fakeStore) { f.deleted, f.err = false, errors.New("db down") })
	c2 := h.dial("u")
	send(t, c2, map[string]any{"type": "subscribe", "channel": "bbox", "bbox": sfoBbox})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _, err := c2.Read(ctx)
	if websocket.CloseStatus(err) != websocket.StatusTryAgainLater {
		t.Fatalf("read err %v, want close 1013", err)
	}
}

// ---- unit tests without a network

type fakePositions struct{ list []positions.Aircraft }

func (f fakePositions) View(time.Time) []positions.Aircraft { return f.list }
func (f fakePositions) Blocked(icao string) bool            { return icao == "a81c3e" }

func TestSendTimeBlockFilter(t *testing.T) {
	// A blocked aircraft that slipped into the view is still never sent.
	pos := fakePositions{list: []positions.Aircraft{{Icao24: "a81c3e", Lat: 37.6, Lon: -122.4}, {Icao24: "a4c2f1", Lat: 37.5, Lon: -122.5}}}
	h := New(Config{}, nil, &fakeStore{}, pos, nil)
	c := h.newConn("u", nil)
	c.subs["s1"] = &sub{id: "s1", channel: "bbox", bbox: [4]float64{-123, 37, -122, 38}}
	h.add(c)
	h.Tick(time.Now())
	f := <-c.data
	if strings.Contains(string(f.b), "a81c3e") || !strings.Contains(string(f.b), "a4c2f1") {
		t.Fatalf("frame = %s", f.b)
	}
	// Empty views are still sent (keeps the client's map in sync).
	c.subs["s1"].bbox = [4]float64{0, 0, 1, 1}
	h.Tick(time.Now())
	if f := <-c.data; !strings.Contains(string(f.b), `"aircraft":[]`) {
		t.Fatalf("empty frame = %s", f.b)
	}
}

func TestSlowClientDropsThenCloses(t *testing.T) {
	h := New(Config{QueueSize: 2, SlowClose: 10 * time.Second}, nil, &fakeStore{}, fakePositions{}, nil)
	c := h.newConn("u", nil)
	var closed []websocket.StatusCode
	c.closeFn = func(code websocket.StatusCode, _ string) { closed = append(closed, code) }
	drops := func() float64 { return testutil.ToFloat64(mDropped.WithLabelValues("positions")) }
	start, t0 := drops(), time.Now()
	for i := 0; i < 3; i++ { // nobody drains the queue
		c.enqueueData(t0, frame{"positions", []byte{byte('a' + i)}})
	}
	if d := drops() - start; d != 1 {
		t.Fatalf("dropped %v frames, want 1", d)
	}
	if a, b := <-c.data, <-c.data; string(a.b)+string(b.b) != "bc" {
		t.Fatalf("queue kept %q%q, want the newest frames bc", a.b, b.b)
	}
	c.enqueueData(t0, frame{"positions", []byte("x")})
	c.enqueueData(t0, frame{"positions", []byte("y")})
	c.enqueueData(t0, frame{"positions", []byte("z")}) // full again: fullSince = t0
	c.enqueueData(t0.Add(5*time.Second), frame{"positions", []byte("z")})
	if len(closed) != 0 {
		t.Fatal("closed after 5 s")
	}
	c.enqueueData(t0.Add(11*time.Second), frame{"positions", []byte("z")})
	if len(closed) != 1 || closed[0] != websocket.StatusPolicyViolation {
		t.Fatalf("closed = %v, want one policy-violation close after >10 s full", closed)
	}
	// A successful enqueue resets the timer.
	c2 := h.newConn("u", nil)
	c2.closeFn = func(websocket.StatusCode, string) { t.Fatal("closed") }
	c2.enqueueData(t0, frame{"positions", nil})
	c2.enqueueData(t0, frame{"positions", nil})
	c2.enqueueData(t0, frame{"positions", nil}) // full at t0
	<-c2.data
	c2.enqueueData(t0.Add(8*time.Second), frame{"positions", nil}) // fits: reset
	c2.enqueueData(t0.Add(9*time.Second), frame{"positions", nil}) // full again at 9 s
	c2.enqueueData(t0.Add(15*time.Second), frame{"positions", nil})
}
