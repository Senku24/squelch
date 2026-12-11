package wsload

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestParseBBox(t *testing.T) {
	b, err := ParseBBox("-122.6, 37.4,-122.2,37.8")
	if err != nil || b != [4]float64{-122.6, 37.4, -122.2, 37.8} {
		t.Fatalf("%v %v", b, err)
	}
	for _, bad := range []string{"1,2,3", "0,0,10,1", "1,1,0,2", "a,b,c,d"} {
		if _, err := ParseBBox(bad); err == nil {
			t.Errorf("ParseBBox(%q) should fail", bad)
		}
	}
}

func TestWSURLFrom(t *testing.T) {
	cases := map[string]string{
		"http://localhost:8080":           "ws://localhost:8080/v1/ws",
		"https://api.squelch.example/v1":  "wss://api.squelch.example/v1/ws",
		"https://api.squelch.example/v1/": "wss://api.squelch.example/v1/ws",
	}
	for in, want := range cases {
		got, err := WSURLFrom(in)
		if err != nil || got != want {
			t.Errorf("WSURLFrom(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := WSURLFrom("ftp://x"); err == nil {
		t.Error("ftp should fail")
	}
}

func TestPositionDelay(t *testing.T) {
	recv := time.Date(2026, 12, 11, 10, 1, 0, 500e6, time.UTC)
	d, err := PositionDelay(recv, "2026-12-11T10:00:00.000Z", 60)
	if err != nil || d != 500*time.Millisecond {
		t.Fatalf("delayed sub: %v %v", d, err)
	}
	d, _ = PositionDelay(recv, "2026-12-11T10:01:00.250Z", 0)
	if d != 250*time.Millisecond {
		t.Fatalf("realtime sub: %v", d)
	}
	if _, err := PositionDelay(recv, "nope", 0); err == nil {
		t.Fatal("bad time should fail")
	}
}

func TestShedOrder(t *testing.T) {
	if !ShedOrderOK(map[string]float64{}, map[string]float64{"caption": 10}) {
		t.Fatal("no drops is fine")
	}
	if ShedOrderOK(map[string]float64{"positions": 5}, map[string]float64{"caption": 10}) {
		t.Fatal("positions shed while captions kept must fail")
	}
	if !ShedOrderOK(map[string]float64{"positions": 5, "caption": 50}, map[string]float64{"caption": 10}) {
		t.Fatal("captions shed too is fine")
	}
	if !ShedOrderOK(map[string]float64{"positions": 5}, map[string]float64{}) {
		t.Fatal("no caption traffic: cannot judge, pass")
	}
}

// fakeGateway speaks the subset of contracts/websocket.md the load test uses.
func fakeGateway(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("token") != "tok" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		ctx := r.Context()
		subs := make(chan string, 4)
		go func() {
			for {
				_, data, err := c.Read(ctx)
				if err != nil {
					return
				}
				var m map[string]any
				_ = json.Unmarshal(data, &m)
				switch m["type"] {
				case "subscribe":
					b, _ := json.Marshal(map[string]any{"type": "subscribed", "sub_id": "s1", "channel": m["channel"], "delay_seconds": 0})
					_ = c.Write(ctx, websocket.MessageText, b)
					subs <- "s1"
				case "ping":
					b, _ := json.Marshal(map[string]any{"type": "pong", "t": m["t"]})
					_ = c.Write(ctx, websocket.MessageText, b)
				}
			}
		}()
		select {
		case <-subs:
		case <-ctx.Done():
			return
		}
		tk := time.NewTicker(100 * time.Millisecond)
		defer tk.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-tk.C:
				b, _ := json.Marshal(map[string]any{"type": "positions", "sub_id": "s1", "t": now.Add(-20 * time.Millisecond).UTC().Format(TimeLayout),
					"aircraft": []map[string]any{{"icao24": "a1b2c3"}}})
				if c.Write(ctx, websocket.MessageText, b) != nil {
					return
				}
			}
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func baseCfg(api string) Config {
	return Config{
		APIURL: api, Conns: 20, ConnectRate: 200, Hold: 600 * time.Millisecond, Storefront: "US",
		BBoxes: [][4]float64{{-122.6, 37.4, -122.2, 37.8}}, PingEvery: 200 * time.Millisecond, DialTimeout: 2 * time.Second,
		ScrapeEvery: 100 * time.Millisecond, Seed: 1,
		MinConnectSuccess: 0.999, MaxConnectP95: 2 * time.Second, MaxPositionP95: 2 * time.Second, MaxPositionP99: 5 * time.Second,
		MinPositionRate: 0.9, MaxDropRate: 0.001,
	}
}

func TestRunAgainstFakeGateway(t *testing.T) {
	srv := fakeGateway(t)
	rep, txt, err := Run(context.Background(), baseCfg(srv.URL), []string{"tok"})
	if err != nil {
		t.Fatal(err)
	}
	res := rep.Results.(Results)
	if res.Connected != 20 || res.Dropped != 0 {
		t.Fatalf("connected %d dropped %d\n%s", res.Connected, res.Dropped, txt)
	}
	if res.Messages["positions"] == 0 || res.PositionDelay.Count == 0 {
		t.Fatalf("no positions measured\n%s", txt)
	}
	if res.PositionDelay.P50MS < 10 || res.PositionDelay.P50MS > 500 {
		t.Fatalf("position delay p50 %.1fms, want ~20ms\n%s", res.PositionDelay.P50MS, txt)
	}
	if res.Pong.Count == 0 {
		t.Fatalf("no pongs\n%s", txt)
	}
	// The fake sends 10 msg/s, so the >= 0.9/s rate check passes.
	if !rep.Pass {
		t.Fatalf("expected pass\n%s\n%+v", txt, rep.Checks)
	}
}

func TestRunCountsAuthFailures(t *testing.T) {
	srv := fakeGateway(t)
	cfg := baseCfg(srv.URL)
	cfg.Conns = 5
	rep, txt, err := Run(context.Background(), cfg, []string{"wrong"})
	if err != nil {
		t.Fatal(err)
	}
	res := rep.Results.(Results)
	if res.ConnectFailed != 5 || rep.Pass {
		t.Fatalf("auth failures not counted\n%s", txt)
	}
	if res.ConnectErrors["http_401"] != 5 {
		t.Fatalf("errors %v", res.ConnectErrors)
	}
}

func TestMintTokens(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/session" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		calls++
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["storefront"] != "US" || len(body["device_id"]) < 8 {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "t-" + body["device_id"], "refresh_token": "r", "expires_in": 900})
	}))
	defer srv.Close()
	toks, err := MintTokens(context.Background(), srv.URL, "US", 7, 1, 3)
	if err != nil || len(toks) != 7 || calls != 7 {
		t.Fatalf("toks %d calls %d err %v", len(toks), calls, err)
	}
}
