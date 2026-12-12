package cdn

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/squelch/squelch/tools/loadtest/internal/profile"
)

// fakeOrigin serves a minimal LL-HLS stream under /v1/live/{feed}/rt/{tok}/.
func fakeOrigin(t *testing.T, failEvery int64) (*httptest.Server, *atomic.Int64) {
	var n atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := n.Add(1)
		if failEvery > 0 && c%failEvery == 0 {
			http.Error(w, "boom", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("X-Cache", "HIT")
		switch {
		case strings.HasSuffix(r.URL.Path, ".m3u8"):
			fmt.Fprint(w, "#EXTM3U\n#EXTINF:2.000,\nopus/10.m4s\n#EXT-X-PRELOAD-HINT:TYPE=PART,URI=\"opus/11.2.m4s\"\n")
		default:
			_, _ = w.Write(make([]byte, 1200))
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

func cfgFor(url string) Config {
	return Config{
		StreamURL: url, Profile: profile.Constant(200, 500*time.Millisecond), Mix: DefaultMix("rt"),
		MaxInFlight: 64, Timeout: 2 * time.Second, ScrapeEvery: 100 * time.Millisecond, Baseline: 100 * time.Millisecond,
		MaxErrorRate: 0.001, MaxMediaP95: 400 * time.Millisecond, MaxMediaP99: time.Second,
		MaxPlaylistP95: 300 * time.Millisecond, MaxBlockingP99: 6 * time.Second, MaxOriginGrowth: 3, Seed: 1,
	}
}

func TestRunSynthetic(t *testing.T) {
	srv, _ := fakeOrigin(t, 0)
	rep, txt, err := Run(context.Background(), cfgFor(srv.URL+"/v1/live/"+feed+"/rt/1.sig/opus.m3u8"))
	if err != nil {
		t.Fatal(err)
	}
	res := rep.Results.(Results)
	if res.Requests != 100 {
		t.Fatalf("requests = %d, want 100\n%s", res.Requests, txt)
	}
	if !rep.Pass {
		t.Fatalf("expected pass:\n%s\n%+v", txt, rep.Checks)
	}
	if res.Cache["hit"] != res.Requests {
		t.Fatalf("cache %v", res.Cache)
	}
}

func TestRunFailsOnErrors(t *testing.T) {
	srv, _ := fakeOrigin(t, 10) // 10% errors (the initial playlist fetch is call 1)
	rep, txt, err := Run(context.Background(), cfgFor(srv.URL+"/v1/live/"+feed+"/rt/1.sig/opus.m3u8"))
	if err != nil {
		t.Fatal(err)
	}
	if rep.Pass {
		t.Fatalf("10%% errors must fail:\n%s", txt)
	}
}

func TestRates(t *testing.T) {
	r := Rates([]Point{{0, 0}, {5, 50}, {10, 550}, {15, 10}})
	if len(r) != 3 || r[0].PerSec != 10 || r[1].PerSec != 100 || r[2].PerSec != 2 {
		t.Fatalf("rates %+v", r)
	}
	if g := Growth(r, 5); g != 10 {
		t.Fatalf("growth %v", g)
	}
}
