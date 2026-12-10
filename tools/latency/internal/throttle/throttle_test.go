package throttle

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

func origin(t *testing.T, body []byte) *url.URL {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Path", r.URL.Path+"?"+r.URL.RawQuery)
		w.Header().Set("Cache-Control", "max-age=1")
		if r.URL.Path == "/missing" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	return u
}

func through(t *testing.T, p *Proxy) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	return srv
}

func get(t *testing.T, u string) (*http.Response, []byte, time.Duration) {
	t.Helper()
	start := time.Now()
	resp, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, b, time.Since(start)
}

func within(t *testing.T, what string, got, lo, hi time.Duration) {
	t.Helper()
	if got < lo || got > hi {
		t.Errorf("%s took %v, want [%v, %v]", what, got, lo, hi)
	}
}

func TestForwardsUnchanged(t *testing.T) {
	p := New(origin(t, []byte("hello")), Profiles["none"], 1)
	srv := through(t, p)
	resp, b, _ := get(t, srv.URL+"/v1/live/f/rt/tok/opus.m3u8?_HLS_msn=5&_HLS_part=2")
	if string(b) != "hello" || resp.Header.Get("X-Path") != "/v1/live/f/rt/tok/opus.m3u8?_HLS_msn=5&_HLS_part=2" || resp.Header.Get("Cache-Control") != "max-age=1" {
		t.Fatalf("status %d body %q headers %v", resp.StatusCode, b, resp.Header)
	}
	if resp, _, _ := get(t, srv.URL+"/missing"); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status %d, want 404", resp.StatusCode)
	}
	if s := p.Stats(); s.Requests != 2 || s.BytesDown < 5 || s.BytesUp == 0 || s.Spikes != 0 {
		t.Fatalf("stats %+v", s)
	}
}

func TestRoundTripTime(t *testing.T) {
	p := New(origin(t, []byte("x")), Profile{RTT: 120 * time.Millisecond}, 1)
	srv := through(t, p)
	get(t, srv.URL) // warm the connections
	_, _, d := get(t, srv.URL)
	within(t, "a tiny request at 120 ms RTT", d, 120*time.Millisecond, 220*time.Millisecond)
}

func TestJitterStaysInRange(t *testing.T) {
	p := New(&url.URL{}, Profiles["4g"], 7)
	lo, hi := time.Hour, time.Duration(0)
	for range 2000 {
		r := p.rtt()
		lo, hi = min(lo, r), max(hi, r)
	}
	if lo < 110*time.Millisecond || hi > 190*time.Millisecond || hi-lo < 70*time.Millisecond {
		t.Fatalf("RTT range [%v, %v], want spread within 150±40 ms", lo, hi)
	}
	// The same seed gives the same sequence.
	a, b := New(&url.URL{}, Profiles["4g"], 3), New(&url.URL{}, Profiles["4g"], 3)
	for range 50 {
		if a.rtt() != b.rtt() || a.spiked() != b.spiked() {
			t.Fatal("seeded proxies diverge")
		}
	}
}

func TestBandwidthCap(t *testing.T) {
	body := make([]byte, 100_000) // 800 kbit at 4 Mbps = 200 ms
	p := New(origin(t, body), Profile{DownBps: 4_000_000}, 1)
	srv := through(t, p)
	_, b, d := get(t, srv.URL)
	if len(b) != len(body) {
		t.Fatalf("%d bytes", len(b))
	}
	within(t, "100 kB at 4 Mbps", d, 190*time.Millisecond, 400*time.Millisecond)
}

// Both directions of the radio link are shared: two concurrent downloads take as long as one
// download of both bodies.
func TestLinkIsShared(t *testing.T) {
	body := make([]byte, 50_000)
	p := New(origin(t, body), Profile{DownBps: 4_000_000}, 1)
	srv := through(t, p)
	start := time.Now()
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() { get(t, srv.URL) })
	}
	wg.Wait()
	within(t, "2 × 50 kB at 4 Mbps", time.Since(start), 190*time.Millisecond, 400*time.Millisecond)
}

func TestUplinkCap(t *testing.T) {
	p := New(origin(t, nil), Profile{UpBps: 400_000}, 1)
	srv := through(t, p)
	start := time.Now()
	resp, err := http.Post(srv.URL, "application/octet-stream", strings.NewReader(strings.Repeat("a", 10_000))) // 80 kbit at 400 kbps
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	within(t, "10 kB up at 400 kbps", time.Since(start), 190*time.Millisecond, 400*time.Millisecond)
}

func TestSpikesDelayPackets(t *testing.T) {
	body := make([]byte, 3*MSS) // 3 packets, each spiked
	p := New(origin(t, body), Profile{SpikeProb: 1, Spike: 40 * time.Millisecond}, 1)
	srv := through(t, p)
	_, _, d := get(t, srv.URL)
	// Request: 1 packet; response headers: 1 packet; body: 3 packets → 5 spikes.
	within(t, "5 spiked packets of 40 ms", d, 200*time.Millisecond, 400*time.Millisecond)
	if s := p.Stats(); s.Spikes != 5 {
		t.Errorf("spikes %d, want 5", s.Spikes)
	}
}

func TestClientCancelStopsWaiting(t *testing.T) {
	p := New(origin(t, []byte("x")), Profile{RTT: 5 * time.Second}, 1)
	srv := through(t, p)
	c := &http.Client{Timeout: 100 * time.Millisecond}
	start := time.Now()
	if _, err := c.Get(srv.URL); err == nil {
		t.Fatal("no timeout")
	}
	within(t, "cancelled request", time.Since(start), 0, time.Second)
}
