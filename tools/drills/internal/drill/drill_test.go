package drill

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const feedID = "0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b"

// fakeStack is a tiny API + relay with a kill switch. originLag is how long the relay keeps
// serving a disabled feed (its legal_status refresh period); grantLag delays URL refusal.
type fakeStack struct {
	mu         sync.Mutex
	status     string
	disabledAt time.Time
	originLag  time.Duration
	grantLag   time.Duration
	audits     int
	srv        *httptest.Server
}

func newFakeStack(t *testing.T, originLag, grantLag time.Duration) *fakeStack {
	f := &fakeStack{status: "live", originLag: originLag, grantLag: grantLag}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/session", func(w http.ResponseWriter, r *http.Request) {
		var b map[string]string
		_ = json.NewDecoder(r.Body).Decode(&b)
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "tok-" + b["storefront"], "refresh_token": "r", "expires_in": 900})
	})
	mux.HandleFunc("GET /v1/config", func(w http.ResponseWriter, r *http.Request) {
		local := !strings.HasSuffix(r.Header.Get("Authorization"), "UK") && !strings.HasSuffix(r.Header.Get("Authorization"), "IN")
		_ = json.NewEncoder(w).Encode(map[string]any{"edition": "UK", "local_audio_available": local})
	})
	mux.HandleFunc("GET /v1/feeds", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"feeds": []map[string]any{{"id": feedID, "market": "US"}}})
	})
	visible := func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.status == "live" || (f.status == "disabled" && time.Since(f.disabledAt) < f.grantLag)
	}
	mux.HandleFunc("GET /v1/feeds/{id}", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("id") != feedID || !visible() {
			http.Error(w, `{"code":"not_found"}`, http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": feedID, "market": "US"})
	})
	mux.HandleFunc("GET /v1/feeds/{id}/stream", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("id") != feedID || !visible() {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"code":"feed_disabled"}`)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"url": f.srv.URL + "/v1/live/" + feedID + "/d60/1.sig/opus.m3u8", "rendition": "d60"})
	})
	mux.HandleFunc("PUT /v1/admin/feeds/{id}/legal-status", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer admin" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.PathValue("id") != feedID {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var b map[string]string
		_ = json.NewDecoder(r.Body).Decode(&b)
		f.mu.Lock()
		f.status = b["legal_status"]
		if f.status == "disabled" {
			f.disabledAt = time.Now()
		}
		f.audits++
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /v1/live/", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		serving := f.status == "live" || (f.status == "disabled" && time.Since(f.disabledAt) < f.originLag)
		f.mu.Unlock()
		if !serving {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if strings.HasSuffix(r.URL.Path, ".m3u8") {
			msn := time.Now().Unix() / 2
			fmt.Fprintf(w, "#EXTM3U\n#EXTINF:2.000,\nopus/%d.m4s\n#EXTINF:2.000,\nopus/%d.m4s\n", msn-1, msn)
			return
		}
		_, _ = w.Write([]byte("seg"))
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func ksCfg() KillswitchConfig {
	return KillswitchConfig{Feed: feedID, Storefront: "US", PollEvery: 50 * time.Millisecond, Grace: 500 * time.Millisecond,
		StopDeadline: 2 * time.Second, RestoreWithin: 2 * time.Second, Reason: "drill"}
}

func TestKillswitchPasses(t *testing.T) {
	f := newFakeStack(t, 300*time.Millisecond, 0)
	cfg := ksCfg()
	cfg.Audit = func(context.Context, string, time.Time) (int, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.audits, nil
	}
	res := Killswitch(context.Background(), NewAPI(f.srv.URL, "admin", ""), cfg)
	if !res.Pass {
		t.Fatalf("expected pass:\n%s", res.Text())
	}
	if f.status != "live" {
		t.Fatalf("feed not restored: %s", f.status)
	}
	if res.Timings["disable_to_playback_stop"] == "" {
		t.Fatalf("missing timing:\n%s", res.Text())
	}
}

func TestKillswitchFailsWhenOriginKeepsServing(t *testing.T) {
	f := newFakeStack(t, time.Hour, 0)
	res := Killswitch(context.Background(), NewAPI(f.srv.URL, "admin", ""), ksCfg())
	if res.Pass {
		t.Fatalf("origin ignoring the kill switch must fail:\n%s", res.Text())
	}
	if f.status != "live" {
		t.Fatal("feed must be restored even on failure")
	}
}

func TestKillswitchFailsWhenURLsStillIssued(t *testing.T) {
	f := newFakeStack(t, 100*time.Millisecond, time.Hour)
	res := Killswitch(context.Background(), NewAPI(f.srv.URL, "admin", ""), ksCfg())
	if res.Pass || !strings.Contains(res.Text(), "still issuing URLs") {
		t.Fatalf("API issuing URLs after disable must fail:\n%s", res.Text())
	}
}

func TestKillswitchNeedsAdminToken(t *testing.T) {
	f := newFakeStack(t, 0, 0)
	if res := Killswitch(context.Background(), NewAPI(f.srv.URL, "", ""), ksCfg()); res.Pass {
		t.Fatal("missing admin token must fail")
	}
}

func TestLegalAPIOnly(t *testing.T) {
	f := newFakeStack(t, 0, 0)
	res := Legal(context.Background(), NewAPI(f.srv.URL, "admin", ""), LegalConfig{})
	if !res.Pass {
		t.Fatalf("expected pass:\n%s", res.Text())
	}
}

func TestForeignFeeds(t *testing.T) {
	bad, n := foreignFeeds([]byte(`{"feeds":[{"id":"a","market":"US"},{"id":"b","market":"UK"},{"id":"c","market":"IN"}]}`))
	if n != 3 || len(bad) != 2 {
		t.Fatalf("bad=%v n=%d", bad, n)
	}
}

func TestRedactAndLatest(t *testing.T) {
	if got := redact("https://cdn/v1/live/f/rt/123.secret/opus.m3u8"); got != "https://cdn/v1/live/f/rt/<token>/opus.m3u8" {
		t.Fatalf("redact %q", got)
	}
	if latestMSN([]byte("#EXTM3U\nopus/5.m4s\nopus/7.m4s\nopus/6.1.m4s\n")) != 7 {
		t.Fatal("latestMSN")
	}
}
