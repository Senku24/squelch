// Package e2e runs the relay end to end in process: a fake ingest owner streaming live Opus
// over the internal live stream, a Redis lease (miniredis), the feed set, packager and origin,
// and an HTTP player fetching playlists and parts. No hardware, Postgres or network needed.
package e2e

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/redis/go-redis/v9"
	"github.com/squelch/squelch/packages/edgekit/livestream"
	"github.com/squelch/squelch/packages/edgekit/opus"
	"github.com/squelch/squelch/packages/edgekit/urlsign"
	"github.com/squelch/squelch/services/relay/internal/aacenc"
	"github.com/squelch/squelch/services/relay/internal/feedset"
	"github.com/squelch/squelch/services/relay/internal/metrics"
	"github.com/squelch/squelch/services/relay/internal/mp4"
	"github.com/squelch/squelch/services/relay/internal/origin"
	"github.com/squelch/squelch/services/relay/internal/packager"
	"github.com/squelch/squelch/services/relay/internal/upstream"
)

const (
	feedID = "6f1d2c3b-4a59-4e8f-9d7c-1b2a3c4d5e6f"
	token  = "internal-test-token"
)

type wallClock struct{}

func (wallClock) Now() time.Time { return time.Now() }

// liveSet is a mutable stand-in for Postgres' legal-live feed list.
type liveSet struct {
	mu  sync.Mutex
	ids []string
}

func (l *liveSet) LiveFeeds(context.Context) ([]string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.ids...), nil
}

func (l *liveSet) set(ids ...string) { l.mu.Lock(); l.ids = ids; l.mu.Unlock() }

// fakeIngest streams a continuous 440 Hz tone as one long carrier, in real time, with heartbeats.
func fakeIngest(t *testing.T) *httptest.Server {
	enc, err := opus.NewEncoder()
	if err != nil {
		t.Skip("libopus unavailable:", err)
	}
	t.Cleanup(enc.Close)
	var encMu sync.Mutex
	var n int
	frame := func() []byte {
		encMu.Lock()
		defer encMu.Unlock()
		pcm := make([]int16, opus.FrameSamples)
		for i := range pcm {
			pcm[i] = int16(9000 * math.Sin(2*math.Pi*440*float64(n*opus.FrameSamples+i)/opus.SampleRate))
		}
		n++
		p, err := enc.Encode(pcm)
		if err != nil {
			panic(err)
		}
		return p
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != livestream.Path(feedID) {
			w.WriteHeader(http.StatusConflict)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		lw := livestream.NewWriter(w)
		if lw.Write(livestream.Record{Kind: livestream.Open, TsMs: time.Now().UnixMilli(), Payload: []byte("trace-1")}) != nil {
			return
		}
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		hb := time.NewTicker(livestream.HeartbeatInterval)
		defer hb.Stop()
		var seq uint32
		for {
			select {
			case <-r.Context().Done():
				return
			case <-hb.C:
				if lw.Write(livestream.Record{Kind: livestream.Heartbeat, TsMs: time.Now().UnixMilli()}) != nil {
					return
				}
			case <-tick.C:
				seq++
				if lw.Write(livestream.Record{Kind: livestream.Audio, Seq: seq, TsMs: time.Now().UnixMilli(), Payload: frame()}) != nil {
					return
				}
			}
		}
	}))
	t.Cleanup(s.Close)
	return s
}

type player struct {
	t      *testing.T
	base   string
	signer *urlsign.Signer
}

func (p *player) url(rendition, file string) string {
	path, err := p.signer.Path(feedID, rendition, time.Now().Add(urlsign.TTL), file)
	if err != nil {
		p.t.Fatal(err)
	}
	return p.base + path
}

func (p *player) get(u string) (int, http.Header, []byte) {
	p.t.Helper()
	resp, err := http.Get(u)
	if err != nil {
		p.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		p.t.Fatal(err)
	}
	return resp.StatusCode, resp.Header, b
}

// waitPlaylist polls a media playlist until it exists (the first segment needs ~2-4 s).
func (p *player) waitPlaylist(codec string, within time.Duration) (string, http.Header) {
	p.t.Helper()
	deadline := time.Now().Add(within)
	for {
		code, h, body := p.get(p.url(urlsign.RT, codec+".m3u8"))
		if code == 200 {
			return string(body), h
		}
		if code != http.StatusServiceUnavailable || time.Now().After(deadline) {
			p.t.Fatalf("%s.m3u8: %d %s", codec, code, body)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

var hintRE = regexp.MustCompile(`#EXT-X-PRELOAD-HINT:TYPE=PART,URI="(\w+)/(\d+)\.(\d+)\.m4s"`)

func TestRelayEndToEnd(t *testing.T) {
	ing := fakeIngest(t)
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	_ = mr.Set(upstream.LeaseKey(feedID), fmt.Sprintf(`{"instance":"ingest-1","live_url":%q}`, ing.URL))

	shared, err := packager.NewShared()
	if err != nil {
		t.Skip("libopus unavailable:", err)
	}
	ffmpeg, err := aacenc.Lookup("ffmpeg")
	if err != nil {
		t.Log("ffmpeg not installed: AAC fallback checks skipped")
	}
	signer, err := urlsign.New("relay-e2e-signing-key-current", "relay-e2e-signing-key-previous")
	if err != nil {
		t.Fatal(err)
	}
	m := metrics.New()
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	live := &liveSet{}
	live.set(feedID)
	feeds := &feedset.Manager{
		Source:   live,
		Upstream: upstream.LeaseSource{Leases: upstream.RedisLeases{Client: rdb}, Client: http.DefaultClient, Token: token},
		Packager: packager.Config{JitterMs: 200, Retention: 120 * time.Second, FFmpeg: ffmpeg},
		Shared:   shared, Clock: wallClock{}, Metrics: m, Log: log,
	}
	ctx, cancel := context.WithCancel(context.Background())
	runDone := make(chan struct{})
	go func() { defer close(runDone); feeds.Run(ctx, 100*time.Millisecond) }()
	t.Cleanup(func() { cancel(); <-runDone })

	org := &origin.Origin{Feeds: feeds, Signer: signer, Now: time.Now, Metrics: m, Log: log,
		BlockTimeout: origin.DefaultBlockTimeout, JitterMs: 200}
	srv := httptest.NewServer(org.Handler())
	t.Cleanup(srv.Close)
	p := &player{t: t, base: srv.URL, signer: signer}

	// Master playlist.
	code, _, body := p.get(p.url(urlsign.RT, "master.m3u8"))
	if code != 200 || !strings.Contains(string(body), `CODECS="opus"`) || !strings.Contains(string(body), `CODECS="mp4a.40.2"`) {
		t.Fatalf("master: %d %s", code, body)
	}

	// Opus media playlist, then a blocking reload for the hinted part.
	pl, h := p.waitPlaylist("opus", 8*time.Second)
	latest, _ := strconv.ParseInt(h.Get("X-Squelch-Latest-Msn"), 10, 64)
	if now := time.Now().UnixMilli(); latest*2000 > now || now-latest*2000 > 6000 {
		t.Fatalf("latest msn %d is not wall clock (now %d)", latest, now)
	}
	hint := hintRE.FindStringSubmatch(pl)
	if hint == nil {
		t.Fatalf("no preload hint:\n%s", pl)
	}
	msn, _ := strconv.ParseInt(hint[2], 10, 64)
	part, _ := strconv.ParseInt(hint[3], 10, 64)
	start := time.Now()
	code, h, body = p.get(p.url(urlsign.RT, "opus.m3u8") + fmt.Sprintf("?_HLS_msn=%d&_HLS_part=%d", msn, part))
	if code != 200 || h.Get("Cache-Control") != "max-age=1" || !strings.Contains(string(body), fmt.Sprintf(`URI="opus/%d.%d.m4s"`, msn, part)) {
		t.Fatalf("blocking reload: %d %s", code, body)
	}
	if waited := time.Since(start); waited > 2*time.Second {
		t.Fatalf("blocking reload took %s", waited)
	}

	// The part itself: real tone packets, timed on the wall clock.
	code, _, body = p.get(p.url(urlsign.RT, fmt.Sprintf("opus/%d.%d.m4s", msn, part)))
	if code != 200 {
		t.Fatalf("part: %d", code)
	}
	frags, err := mp4.ParseFragments(body)
	if err != nil || len(frags) != 1 {
		t.Fatalf("part fragments: %v", err)
	}
	if want := uint64((msn*2000 + part*400) * 48); frags[0].BaseTime != want || frags[0].SampleDur != 960 || len(frags[0].Samples) != 20 {
		t.Fatalf("part fragment %+v, want base %d", frags[0], want)
	}
	tone := 0
	for _, s := range frags[0].Samples {
		if string(s) != string(shared.Silence) {
			tone++
		}
	}
	if tone < 15 {
		t.Fatalf("only %d of 20 slots carry audio during a continuous carrier", tone)
	}

	// Full segment + init decode with a real decoder.
	_, _, init := p.get(p.url(urlsign.RT, "opus/init.mp4"))
	code, _, seg := p.get(p.url(urlsign.RT, fmt.Sprintf("opus/%d.m4s", latest)))
	if code != 200 {
		t.Fatalf("segment %d: %d", latest, code)
	}
	if frags, err := mp4.ParseFragments(seg); err != nil || len(frags) != 5 {
		t.Fatalf("segment: %d fragments, %v", len(frags), err)
	}
	decode(t, ffmpeg, append(append([]byte{}, init...), seg...))

	// d60: nothing is 60 s old yet, and the live segment is never served on a d60 token.
	if code, _, _ := p.get(p.url(urlsign.D60, fmt.Sprintf("opus/%d.m4s", latest))); code != 404 {
		t.Fatalf("d60 live segment: %d", code)
	}
	if code, _, _ := p.get(p.url(urlsign.D60, "opus.m3u8")); code != http.StatusServiceUnavailable {
		t.Fatalf("d60 playlist before 60 s: %d", code)
	}

	// AAC-LC fallback.
	if ffmpeg != "" {
		apl, _ := p.waitPlaylist("aac", 8*time.Second)
		if !strings.Contains(apl, "PART-TARGET=0.448") || !strings.Contains(apl, `#EXT-X-MAP:URI="aac/init.mp4"`) {
			t.Fatalf("aac playlist:\n%s", apl)
		}
		segs := regexp.MustCompile(`aac/(\d+)\.m4s`).FindAllStringSubmatch(apl, -1)
		aseg := segs[len(segs)-1][1]
		_, _, ainit := p.get(p.url(urlsign.RT, "aac/init.mp4"))
		code, _, abody := p.get(p.url(urlsign.RT, "aac/"+aseg+".m4s"))
		if code != 200 {
			t.Fatalf("aac segment: %d", code)
		}
		afr, err := mp4.ParseFragments(abody)
		if err != nil || len(afr) != 5 {
			t.Fatalf("aac segment: %d fragments, %v", len(afr), err)
		}
		n, _ := strconv.ParseInt(aseg, 10, 64)
		total := 0
		for i, f := range afr {
			nominal := uint64((n*2000 + int64(i)*400) * 16)
			// Boundaries fall on the AAC frame at or after the nominal time.
			if f.SampleDur != 1024 || f.BaseTime < nominal || f.BaseTime >= nominal+1024 {
				t.Fatalf("aac part %d: base %d (nominal %d) dur %d", i, f.BaseTime, nominal, f.SampleDur)
			}
			total += len(f.Samples)
		}
		if total < 31 || total > 32 {
			t.Fatalf("aac segment holds %d frames, want 31-32", total)
		}
		decode(t, ffmpeg, append(append([]byte{}, ainit...), abody...))
	}

	// Metrics.
	if v := testutil.ToFloat64(m.UpstreamConnected.WithLabelValues(feedID)); v != 1 {
		t.Errorf("relay_upstream_connected = %v", v)
	}
	if v := testutil.ToFloat64(m.PartsPublished.WithLabelValues(feedID, packager.CodecOpus)); v < 5 {
		t.Errorf("relay_parts_published_total{opus} = %v", v)
	}
	if v := testutil.CollectAndCount(m.Requests); v == 0 {
		t.Error("relay_requests_total has no series")
	}

	// Kill switch: the feed stops being legal-live → 404 on the next refresh.
	live.set()
	deadline := time.Now().Add(3 * time.Second)
	for {
		code, _, _ := p.get(p.url(urlsign.RT, "opus.m3u8"))
		if code == 404 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("feed still served after kill switch: %d", code)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if code, _, _ := p.get(p.url(urlsign.RT, fmt.Sprintf("opus/%d.m4s", latest))); code != 404 {
		t.Fatalf("killed feed media: %d", code)
	}
}

// decode runs the bytes through ffmpeg (skipped without it).
func decode(t *testing.T, ffmpeg string, file []byte) {
	t.Helper()
	if ffmpeg == "" {
		return
	}
	path := filepath.Join(t.TempDir(), "media.mp4")
	if err := os.WriteFile(path, file, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(ffmpeg, "-v", "error", "-i", path, "-f", "null", "-").CombinedOutput()
	var ee *exec.ExitError
	if errors.As(err, &ee) || strings.TrimSpace(string(out)) != "" {
		t.Fatalf("ffmpeg cannot decode: %v: %s", err, out)
	}
}
