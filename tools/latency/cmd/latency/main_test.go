package main

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/squelch/squelch/packages/edgekit/opus"
	"github.com/squelch/squelch/packages/edgekit/urlsign"
	"github.com/squelch/squelch/tools/latency/internal/beeps"
	"github.com/squelch/squelch/tools/latency/internal/fakeorigin"
)

const feed = "0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b"

const publish = 200 * time.Millisecond // the relay's jitter: parts publish 200 ms after they end

type liveFeed struct {
	origin *fakeorigin.Origin
	url    string // media playlist
	log    string // beep log
}

// startFeed serves a fake relay feed whose beeps sit mediaDelay after their air time, and writes
// the beep log for the whole test (the harness only expects beeps aired while it plays).
func startFeed(t *testing.T, mediaDelay time.Duration) liveFeed {
	t.Helper()
	if _, err := opus.NewEncoder(); err != nil {
		t.Skipf("libopus unavailable: %v", err)
	}
	now := time.Now()
	o, err := fakeorigin.New(fakeorigin.Config{FeedID: feed, Base: now.Add(-10 * time.Second), BeepEvery: time.Second,
		MediaDelay: mediaDelay, Publish: publish})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(o)
	t.Cleanup(srv.Close)
	log := filepath.Join(t.TempDir(), "beeps.jsonl")
	var b bytes.Buffer
	if err := o.WriteLog(&b, now.Add(-10*time.Second), now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(log, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return liveFeed{origin: o, url: srv.URL + "/v1/live/" + feed + "/rt/1765360000.sig/opus.m3u8", log: log}
}

// alignStart waits until a part was published 20 ms ago, so the player's start position, and
// with it every ear time, is known to a few milliseconds: the newest part ends at
// now − publish − 20 ms and playback starts PART-HOLD-BACK (1.2 s) before that.
func alignStart() time.Duration {
	const phase = 20 * time.Millisecond
	for {
		ms := time.Now().Add(-publish).UnixMilli() % 400
		if ms >= 20 && ms < 25 {
			return phase
		}
		time.Sleep(time.Millisecond)
	}
}

func runHarness(t *testing.T, args ...string) (int, Report, string) {
	t.Helper()
	rep := filepath.Join(t.TempDir(), "report.json")
	prom := filepath.Join(t.TempDir(), "metrics.prom")
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), append(args, "--report", rep, "--metrics", prom), &stdout, &stderr)
	t.Logf("exit %d\n%s%s", code, stdout.String(), stderr.String())
	var r Report
	if code != exitError {
		b, err := os.ReadFile(rep)
		if err != nil {
			t.Fatal(err)
		}
		// Decode the shape written to disk (summary values may be null).
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(b, &raw); err != nil {
			t.Fatal(err)
		}
		delete(raw, "air_to_ear_seconds")
		b, _ = json.Marshal(raw)
		if err := json.Unmarshal(b, &r); err != nil {
			t.Fatal(err)
		}
		m, err := os.ReadFile(prom)
		if err != nil || !strings.Contains(string(m), `air_to_ear_seconds_bucket{feed="`+feed+`",profile=`) {
			t.Fatalf("metrics file: %v\n%s", err, m)
		}
	}
	return code, r, stdout.String()
}

// End to end against a fake relay: the harness measures a known injected delay. Every beep's
// air-to-ear latency is mediaDelay + publish lag + start phase + PART-HOLD-BACK (+ the onset
// window and codec delay, 0–30 ms) and must come out within ±250 ms of that. A 2 s longer
// injected delay moves every measurement by 2 s and fails the p50 gate.
func TestMeasuresKnownDelay(t *testing.T) {
	for _, c := range []struct {
		delay time.Duration
		code  int
	}{
		{500 * time.Millisecond, exitPass},
		{2500 * time.Millisecond, exitFail},
	} {
		t.Run(c.delay.String(), func(t *testing.T) {
			f := startFeed(t, c.delay)
			phase := alignStart()
			want := c.delay + publish + phase + 1200*time.Millisecond + 15*time.Millisecond
			code, r, out := runHarness(t, "--url", f.url, "--beep-log", f.log, "--duration", "6s",
				"--max-latency", "6s", "--expect-within", "4500ms", "--min-beeps", "3")
			if code != c.code {
				t.Fatalf("exit %d, want %d", code, c.code)
			}
			if len(r.Matched) < 3 || len(r.Missed) != 0 || r.Unmatched != 0 {
				t.Fatalf("matched %d missed %d unmatched %d", len(r.Matched), len(r.Missed), r.Unmatched)
			}
			for _, m := range r.Matched {
				got := time.Duration(m.AirToEarS * float64(time.Second))
				if d := got - want; d < -250*time.Millisecond || d > 250*time.Millisecond {
					t.Errorf("beep %d: air-to-ear %v, want %v ± 250 ms", m.I, got, want)
				}
				if lag := m.MediaLagMs - c.delay.Milliseconds(); lag < 0 || lag > 30 {
					t.Errorf("beep %d: media lag %d ms, want %d..+30", m.I, m.MediaLagMs, c.delay.Milliseconds())
				}
			}
			if r.Feed != feed || r.Profile != "none" || r.Pass != (c.code == exitPass) {
				t.Errorf("report feed %q profile %q pass %v", r.Feed, r.Profile, r.Pass)
			}
			if !strings.Contains(out, "REDACTED") && strings.Contains(out, "1765360000.sig") {
				t.Error("token printed")
			}
		})
	}
}

// Through the throttled 4G profile the player starts later behind the edge (each request pays
// 150 ± 40 ms RTT) but the relay-like stream still passes the gate.
func TestThrottled4G(t *testing.T) {
	if testing.Short() {
		t.Skip("throttled end-to-end run in -short mode")
	}
	f := startFeed(t, 240*time.Millisecond)
	code, r, _ := runHarness(t, "--url", f.url, "--beep-log", f.log, "--duration", "8s", "--throttle", "4g",
		"--max-latency", "6s", "--expect-within", "5s", "--min-beeps", "4")
	if code != exitPass {
		t.Fatalf("exit %d", code)
	}
	if r.Throttle == nil || r.Throttle.Requests < 20 || r.Profile != "4g" {
		t.Fatalf("throttle stats %+v profile %q", r.Throttle, r.Profile)
	}
	lo := (240*time.Millisecond + publish + 1200*time.Millisecond).Seconds()
	for _, m := range r.Matched {
		if m.AirToEarS < lo || m.AirToEarS > lo+1.5 {
			t.Errorf("beep %d: %.3f s, want %.2f..%.2f", m.I, m.AirToEarS, lo, lo+1.5)
		}
	}
}

func TestFlags(t *testing.T) {
	for name, args := range map[string][]string{
		"nothing":         {},
		"both sources":    {"--url", "http://x/a.m3u8", "--origin", "http://x", "--feed", "f", "--beep-log", "b"},
		"origin w/o feed": {"--origin", "http://x", "--beep-log", "b"},
		"no beep log":     {"--url", "http://x/a.m3u8"},
		"bad profile":     {"--url", "http://x/a.m3u8", "--beep-log", "b", "--throttle", "5g"},
		"extra args":      {"--url", "http://x/a.m3u8", "--beep-log", "b", "more"},
	} {
		var stderr bytes.Buffer
		if code := run(context.Background(), args, &bytes.Buffer{}, &stderr); code != exitError {
			t.Errorf("%s: exit %d, want %d", name, code, exitError)
		}
	}
}

func TestSignedURL(t *testing.T) {
	t.Setenv("TEST_SIGNING_KEY", "dev-url-signing-key-current-change-me")
	o := &options{origin: "http://localhost:8088/", feed: feed, rendition: urlsign.RT, keyEnv: "TEST_SIGNING_KEY"}
	now := time.Unix(1765360000, 0)
	u, err := o.streamURL(now)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(u, "http://localhost:8088/v1/live/"+feed+"/rt/1765360300.") || !strings.HasSuffix(u, "/opus.m3u8") {
		t.Fatalf("url %s", u)
	}
	s, _ := urlsign.New("dev-url-signing-key-current-change-me", "")
	tok := strings.Split(u, "/")[7]
	if err := s.Verify(feed, urlsign.RT, tok, now, true); err != nil {
		t.Fatalf("relay would reject the token: %v", err)
	}
	if feedOf(u) != feed || feedOf("http://x/other") != "" {
		t.Error("feedOf")
	}
	if got := redactURL(u + "?_HLS_msn=3"); got != "http://localhost:8088/v1/live/"+feed+"/rt/REDACTED/opus.m3u8" {
		t.Errorf("redact %s", got)
	}
	t.Setenv("TEST_SIGNING_KEY", "short")
	if _, err := o.streamURL(now); err == nil {
		t.Error("short key accepted")
	}
}

func TestClassRepeat(t *testing.T) {
	var recs []beeps.Record
	for i := range 5 {
		recs = append(recs, beeps.Record{AirMs: int64(i) * 5000})
	}
	if got := classRepeat(recs); got != 40*time.Second {
		t.Errorf("repeat %v, want 40s", got)
	}
	if classRepeat(recs[:2]) != 0 {
		t.Error("too few records")
	}
	if fmtS(math.Inf(1)) != "never" || fmtS(math.NaN()) != "n/a" || fmtS(1.5) != "1.500s" {
		t.Error("fmtS")
	}
}
