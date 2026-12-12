package player

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/squelch/squelch/packages/edgekit/opus"
	"github.com/squelch/squelch/tools/latency/internal/fakeorigin"
)

const feed = "0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b"

func needOpus(t *testing.T) {
	t.Helper()
	if _, err := opus.NewDecoder(); err != nil {
		t.Skipf("libopus unavailable: %v", err)
	}
}

func serve(t *testing.T, o http.Handler) string {
	t.Helper()
	srv := httptest.NewServer(o)
	t.Cleanup(srv.Close)
	return srv.URL + "/v1/live/" + feed + "/rt/1765360000.abc/"
}

// The player follows the live edge, hears every beep exactly once, and its ear times follow the
// playback model: ear − media is the live offset fixed at start (no stalls on a local origin).
func TestFollowsLiveEdgeAndHearsBeeps(t *testing.T) {
	needOpus(t)
	now := time.Now()
	o, err := fakeorigin.New(fakeorigin.Config{FeedID: feed, Base: now.Add(-10 * time.Second), BeepEvery: time.Second,
		MediaDelay: 300 * time.Millisecond, Publish: 200 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	base := serve(t, o)
	ctx, cancel := context.WithTimeout(context.Background(), 4500*time.Millisecond)
	defer cancel()
	res, err := Run(ctx, Config{URL: base + "master.m3u8", Logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	if res.MediaURL != base+"opus.m3u8" {
		t.Errorf("media URL %s", res.MediaURL)
	}
	// Start: PART-HOLD-BACK (1.2 s) behind the newest part, which is 200..600 ms old.
	if res.LiveOffsetMs < 1400 || res.LiveOffsetMs > 2050 {
		t.Errorf("live offset %d ms, want 1400..2050", res.LiveOffsetMs)
	}
	if len(res.Stalls) != 0 || res.Gaps != 0 {
		t.Errorf("stalls %v gaps %d", res.Stalls, res.Gaps)
	}
	if res.Parts < 12 || res.HintHits < 8 || res.Errors != 0 {
		t.Errorf("parts %d hint hits %d errors %d", res.Parts, res.HintHits, res.Errors)
	}
	if len(res.Heard) < 4 {
		t.Fatalf("heard %d beeps", len(res.Heard))
	}
	seen := map[int64]bool{}
	for _, h := range res.Heard {
		// Which beep: media = air + 300 ms; air = base + (i+1) s.
		var i int
		for i = 0; o.AirMs(i)+300 < h.Media.Milliseconds()-30; i++ {
		}
		air := o.AirMs(i)
		if seen[air] {
			t.Errorf("beep at %d heard twice", air)
		}
		seen[air] = true
		if want := 700 + 150*float64(i%8); h.FreqHz != want {
			t.Errorf("beep %d: %v Hz, want %v", i, h.FreqHz, want)
		}
		if lag := h.Media.Milliseconds() - air - 300; lag < 0 || lag > 30 {
			t.Errorf("beep %d onset %d ms after its first frame, want 0..30 (one window + codec delay)", i, lag)
		}
		if d := h.Ear.Sub(time.Unix(0, int64(h.Media))).Milliseconds() - res.LiveOffsetMs; d < -1 || d > 1 {
			t.Errorf("beep %d: ear − media differs from the live offset by %d ms", i, d)
		}
	}
}

func TestRejectsUnplayableStreams(t *testing.T) {
	aacOnly := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=48000,CODECS=\"mp4a.40.2\"\naac.m3u8\n"))
	})
	notLL := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("#EXTM3U\n#EXT-X-TARGETDURATION:2\n#EXT-X-MAP:URI=\"init.mp4\"\n#EXTINF:2,\n1.m4s\n"))
	})
	gone := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "forbidden", http.StatusForbidden) })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := Run(ctx, Config{URL: serve(t, aacOnly) + "master.m3u8", Decoder: nopDecoder{}}); !errors.Is(err, ErrNotOpus) {
		t.Errorf("AAC-only: %v", err)
	}
	if _, err := Run(ctx, Config{URL: serve(t, notLL) + "opus.m3u8", Decoder: nopDecoder{}}); err == nil {
		t.Error("playlist without parts: no error")
	}
	_, err := Run(ctx, Config{URL: serve(t, gone) + "opus.m3u8", Decoder: nopDecoder{}})
	var he *HTTPError
	if !errors.As(err, &he) || he.Code != http.StatusForbidden {
		t.Errorf("403: %v", err)
	}
}

func TestRedactsToken(t *testing.T) {
	u, _ := url.Parse("http://cdn/v1/live/f/rt/1765360000.sig/opus.m3u8?_HLS_msn=1")
	if got := redact(u); got != "http://cdn/v1/live/f/rt/REDACTED/opus.m3u8" {
		t.Fatalf("redact = %s", got)
	}
}

type nopDecoder struct{}

func (nopDecoder) Decode([]byte) ([]int16, error) { return make([]int16, 320), nil }
