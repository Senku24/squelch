package origin

import (
	"bytes"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/squelch/squelch/packages/edgekit/urlsign"
	"github.com/squelch/squelch/services/relay/internal/metrics"
	"github.com/squelch/squelch/services/relay/internal/mp4"
	"github.com/squelch/squelch/services/relay/internal/packager"
	"github.com/squelch/squelch/services/relay/internal/track"
)

const (
	feedID    = "0b9c3f8e-6a2d-4a8e-9a43-2f0c1d7e5b11"
	t0        = int64(1_800_000_000_000) // ms, segment aligned
	partTicks = 19200                    // 400 ms at 48 kHz
)

type fakeFeeds map[string]*packager.Feed

func (f fakeFeeds) Get(id string) (*packager.Feed, bool) { p, ok := f[id]; return p, ok }

type env struct {
	t      *testing.T
	o      *Origin
	srv    *httptest.Server
	feed   *packager.Feed
	signer *urlsign.Signer
	mu     sync.Mutex
	now    time.Time
}

func newEnv(t *testing.T) *env {
	t.Helper()
	signer, err := urlsign.New("current-signing-key-0123456789", "previous-signing-key-0123456789")
	if err != nil {
		t.Fatal(err)
	}
	feed := &packager.Feed{ID: feedID, Opus: track.New(48000, []byte("init"), 300)}
	e := &env{t: t, feed: feed, signer: signer, now: time.UnixMilli(t0)}
	e.o = &Origin{
		Feeds: fakeFeeds{feedID: feed}, Signer: signer, Now: e.clock, Metrics: metrics.New(),
		Log: slog.New(slog.DiscardHandler), BlockTimeout: DefaultBlockTimeout, JitterMs: 200,
	}
	e.srv = httptest.NewServer(e.o.Handler())
	t.Cleanup(e.srv.Close)
	return e
}

func (e *env) clock() time.Time { e.mu.Lock(); defer e.mu.Unlock(); return e.now }
func (e *env) setNow(ms int64)  { e.mu.Lock(); e.now = time.UnixMilli(ms); e.mu.Unlock() }

// publish adds Opus parts [from, to] (global part indexes).
func (e *env) publish(from, to int64) {
	for i := from; i <= to; i++ {
		e.feed.Opus.Publish(track.Part{Index: i, Start: i * partTicks, Dur: partTicks,
			Data: mp4.Fragment(uint32(i), uint64(i*partTicks), 960, make([][]byte, 20))})
	}
}

func (e *env) url(rendition string, exp time.Time, file string) string {
	p, err := e.signer.Path(feedID, rendition, exp, file)
	if err != nil {
		e.t.Fatal(err)
	}
	return e.srv.URL + p
}

func (e *env) get(u string) (*http.Response, string) {
	e.t.Helper()
	resp, err := http.Get(u)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func seg(n int64) int64 { return t0/2000 + n } // msn of the nth segment after t0

func TestRTPlaylist(t *testing.T) {
	e := newEnv(t)
	first := seg(0) * 5
	e.publish(first, first+20*5+1) // 20 complete segments + 2 parts of the next
	e.setNow((first+20*5+2)*400 + 200)
	resp, body := e.get(e.url(urlsign.RT, e.clock().Add(5*time.Minute), "opus.m3u8"))
	if resp.StatusCode != 200 {
		t.Fatalf("status %d: %s", resp.StatusCode, body)
	}
	lastSeg := seg(19)
	want := []string{
		"#EXTM3U", "#EXT-X-VERSION:9", "#EXT-X-TARGETDURATION:2", "#EXT-X-PART-INF:PART-TARGET=0.4",
		"#EXT-X-SERVER-CONTROL:CAN-BLOCK-RELOAD=YES,PART-HOLD-BACK=1.2",
		fmt.Sprintf("#EXT-X-MEDIA-SEQUENCE:%d", lastSeg-14), `#EXT-X-MAP:URI="opus/init.mp4"`,
		"#EXT-X-PROGRAM-DATE-TIME:" + time.UnixMilli((lastSeg-14)*2000).UTC().Format("2006-01-02T15:04:05.000Z"),
	}
	lines := strings.Split(strings.TrimSpace(body), "\n")
	for i, w := range want {
		if lines[i] != w {
			t.Fatalf("line %d = %q, want %q\n%s", i, lines[i], w, body)
		}
	}
	if n := strings.Count(body, "#EXTINF:2.000,"); n != 15 {
		t.Errorf("%d segments, want 15 (30 s)", n)
	}
	if n := strings.Count(body, "#EXT-X-PART:"); n != 3*5+2 {
		t.Errorf("%d parts, want 17 (3 segments + in progress)", n)
	}
	if !strings.Contains(body, fmt.Sprintf(`#EXT-X-PART:DURATION=0.4,URI="opus/%d.0.m4s",INDEPENDENT=YES`, lastSeg-2)) ||
		strings.Contains(body, fmt.Sprintf(`URI="opus/%d.4.m4s"`, lastSeg-3)) {
		t.Errorf("part window wrong:\n%s", body)
	}
	if !strings.HasSuffix(body, fmt.Sprintf("#EXT-X-PRELOAD-HINT:TYPE=PART,URI=\"opus/%d.2.m4s\"\n", lastSeg+1)) {
		t.Errorf("preload hint wrong:\n%s", body)
	}
	h := resp.Header
	if h.Get("X-Squelch-Latest-Msn") != strconv.FormatInt(lastSeg, 10) || h.Get("Cache-Control") != "no-cache" ||
		h.Get("Access-Control-Allow-Origin") != "*" || h.Get("X-Squelch-Feed") != feedID || h.Get("X-Squelch-Rendition") != "rt" ||
		h.Get("Content-Type") != "application/vnd.apple.mpegurl" {
		t.Errorf("headers %v", h)
	}

	// Media and init caching.
	resp, _ = e.get(e.url(urlsign.RT, e.clock().Add(time.Minute), fmt.Sprintf("opus/%d.m4s", lastSeg)))
	if resp.StatusCode != 200 || resp.Header.Get("Cache-Control") != "max-age=120, immutable" {
		t.Fatalf("segment: %d %v", resp.StatusCode, resp.Header)
	}
	resp, _ = e.get(e.url(urlsign.RT, e.clock().Add(time.Minute), "opus/init.mp4"))
	if resp.StatusCode != 200 || resp.Header.Get("Cache-Control") != "max-age=86400" {
		t.Fatalf("init: %d %v", resp.StatusCode, resp.Header)
	}
	resp, body = e.get(e.url(urlsign.RT, e.clock().Add(time.Minute), "master.m3u8"))
	if resp.StatusCode != 200 || !strings.Contains(body, "opus.m3u8") || !strings.Contains(body, "aac.m3u8") {
		t.Fatalf("master: %d %s", resp.StatusCode, body)
	}
	// AAC disabled (no ffmpeg): Opus unaffected, aac.m3u8 is 503.
	if resp, _ := e.get(e.url(urlsign.RT, e.clock().Add(time.Minute), "aac.m3u8")); resp.StatusCode != 503 {
		t.Fatalf("aac without encoder: %d", resp.StatusCode)
	}
}

func TestSegmentFragmentsParse(t *testing.T) {
	e := newEnv(t)
	e.publish(seg(0)*5, seg(0)*5+4)
	e.setNow(seg(1)*2000 + 200)
	resp, body := e.get(e.url(urlsign.RT, e.clock().Add(time.Minute), fmt.Sprintf("opus/%d.m4s", seg(0))))
	if resp.StatusCode != 200 {
		t.Fatal(resp.StatusCode)
	}
	frags, err := mp4.ParseFragments([]byte(body))
	if err != nil || len(frags) != 5 {
		t.Fatalf("%d fragments, %v", len(frags), err)
	}
	if frags[0].BaseTime != uint64(seg(0)*2000*48) || frags[4].BaseTime != uint64((seg(0)*2000+1600)*48) {
		t.Fatalf("base times %d %d", frags[0].BaseTime, frags[4].BaseTime)
	}
}

func TestD60(t *testing.T) {
	e := newEnv(t)
	first := seg(0) * 5
	e.publish(first, first+60*5-1) // 120 s
	nowMs := seg(60)*2000 + 500
	e.setNow(nowMs)
	exp := e.clock().Add(5 * time.Minute)
	resp, body := e.get(e.url(urlsign.D60, exp, "opus.m3u8"))
	if resp.StatusCode != 200 {
		t.Fatalf("status %d: %s", resp.StatusCode, body)
	}
	if strings.Contains(body, "#EXT-X-PART") || strings.Contains(body, "PRELOAD-HINT") {
		t.Fatalf("d60 lists parts:\n%s", body)
	}
	if n := strings.Count(body, "#EXTINF:"); n != 15 {
		t.Fatalf("%d segments, want 15", n)
	}
	latest, _ := strconv.ParseInt(resp.Header.Get("X-Squelch-Latest-Msn"), 10, 64)
	if (latest+1)*2000 > nowMs-60000 || (latest+2)*2000 <= nowMs-60000 {
		t.Fatalf("latest d60 segment %d at now %d", latest, nowMs)
	}
	if !strings.Contains(body, fmt.Sprintf("opus/%d.m4s\n", latest)) || strings.Contains(body, fmt.Sprintf("opus/%d.m4s", latest+1)) {
		t.Fatalf("playlist edge wrong:\n%s", body)
	}
	if resp, _ := e.get(e.url(urlsign.D60, exp, fmt.Sprintf("opus/%d.m4s", latest))); resp.StatusCode != 200 {
		t.Fatalf("d60 old segment: %d", resp.StatusCode)
	}
	// Newer media is stored but never served on a d60 token.
	for _, f := range []string{fmt.Sprintf("opus/%d.m4s", latest+1), fmt.Sprintf("opus/%d.m4s", seg(59)),
		fmt.Sprintf("opus/%d.0.m4s", latest), fmt.Sprintf("opus/%d.0.m4s", seg(59))} {
		if resp, _ := e.get(e.url(urlsign.D60, exp, f)); resp.StatusCode != 404 {
			t.Errorf("d60 %s: %d, want 404", f, resp.StatusCode)
		}
	}
	// An rt token is not a d60 token and vice versa.
	rtTok, _ := e.signer.Token(feedID, urlsign.RT, exp)
	if resp, _ := e.get(fmt.Sprintf("%s/v1/live/%s/d60/%s/opus.m3u8", e.srv.URL, feedID, rtTok)); resp.StatusCode != 403 {
		t.Errorf("rt token on d60: %d", resp.StatusCode)
	}
	d60Tok, _ := e.signer.Token(feedID, urlsign.D60, exp)
	if resp, _ := e.get(fmt.Sprintf("%s/v1/live/%s/rt/%s/opus.m3u8", e.srv.URL, feedID, d60Tok)); resp.StatusCode != 403 {
		t.Errorf("d60 token on rt: %d", resp.StatusCode)
	}
}

func TestTokenValidity(t *testing.T) {
	e := newEnv(t)
	first := seg(0) * 5
	e.publish(first, first+5*5-1)
	nowMs := seg(5)*2000 + 300
	e.setNow(nowMs)
	now := e.clock()
	expired := now.Add(-time.Second)           // grant expired: cannot start, can continue
	stale := now.Add(-time.Hour - time.Second) // past the session window
	prev, _ := urlsign.New("previous-signing-key-0123456789", "")
	prevPath, _ := prev.Path(feedID, urlsign.RT, now.Add(time.Minute), "master.m3u8")
	cases := []struct {
		name string
		url  string
		code int
	}{
		{"valid master", e.url("rt", now.Add(time.Minute), "master.m3u8"), 200},
		{"previous key", e.srv.URL + prevPath, 200},
		{"bad signature", fmt.Sprintf("%s/v1/live/%s/rt/%d.AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA/master.m3u8", e.srv.URL, feedID, now.Add(time.Minute).Unix()), 403},
		{"malformed token", fmt.Sprintf("%s/v1/live/%s/rt/nonsense/master.m3u8", e.srv.URL, feedID), 403},
		{"other feed's token", strings.Replace(e.url("rt", now.Add(time.Minute), "master.m3u8"), feedID, "11111111-1111-1111-1111-111111111111", 1), 403},
		{"expired master (starting)", e.url("rt", expired, "master.m3u8"), 403},
		{"expired playlist without _HLS_msn (starting)", e.url("rt", expired, "opus.m3u8"), 403},
		{"expired blocking reload (continuing)", e.url("rt", expired, "opus.m3u8") + fmt.Sprintf("?_HLS_msn=%d", seg(4)), 200},
		{"expired part (continuing)", e.url("rt", expired, fmt.Sprintf("opus/%d.1.m4s", seg(4))), 200},
		{"expired segment (continuing)", e.url("rt", expired, fmt.Sprintf("opus/%d.m4s", seg(4))), 200},
		{"expired init (continuing)", e.url("rt", expired, "opus/init.mp4"), 200},
		{"part past session window", e.url("rt", stale, fmt.Sprintf("opus/%d.1.m4s", seg(4))), 403},
		{"unknown rendition", strings.Replace(e.url("rt", now.Add(time.Minute), "master.m3u8"), "/rt/", "/hq/", 1), 404},
		{"unknown codec", e.url("rt", now.Add(time.Minute), "mp3/init.mp4"), 404},
		{"unknown file", e.url("rt", now.Add(time.Minute), "index.html"), 404},
		{"_HLS_part without _HLS_msn", e.url("rt", now.Add(time.Minute), "opus.m3u8") + "?_HLS_part=1", 400},
		{"bad _HLS_msn", e.url("rt", now.Add(time.Minute), "opus.m3u8") + "?_HLS_msn=x", 400},
		{"evicted segment", e.url("rt", now.Add(time.Minute), fmt.Sprintf("opus/%d.m4s", seg(-10))), 404},
		{"far future part", e.url("rt", now.Add(time.Minute), fmt.Sprintf("opus/%d.0.m4s", seg(50))), 404},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if resp, body := e.get(c.url); resp.StatusCode != c.code {
				t.Fatalf("status %d, want %d: %s", resp.StatusCode, c.code, body)
			} else if resp.Header.Get("Access-Control-Allow-Origin") != "*" {
				t.Fatal("missing CORS header")
			}
		})
	}
	// A feed the relay does not serve (not legal-live) is 404 even with a valid token.
	delete(e.o.Feeds.(fakeFeeds), feedID)
	if resp, _ := e.get(e.url("rt", now.Add(time.Minute), "master.m3u8")); resp.StatusCode != 404 {
		t.Fatalf("not live: %d", resp.StatusCode)
	}
}

func TestBlockingReload(t *testing.T) {
	e := newEnv(t)
	first := seg(0) * 5
	e.publish(first, first+5*5-1) // segments 0..4 complete
	e.setNow(seg(5)*2000 + 200)
	exp := e.clock().Add(time.Minute)

	// Already available: answers at once with max-age=1.
	resp, _ := e.get(e.url("rt", exp, "opus.m3u8") + fmt.Sprintf("?_HLS_msn=%d", seg(4)))
	if resp.StatusCode != 200 || resp.Header.Get("Cache-Control") != "max-age=1" {
		t.Fatalf("immediate: %d %v", resp.StatusCode, resp.Header)
	}

	// Waits for msn 5 part 1.
	type result struct {
		code int
		body string
		at   time.Time
	}
	done := make(chan result, 1)
	go func() {
		resp, body := e.get(e.url("rt", exp, "opus.m3u8") + fmt.Sprintf("?_HLS_msn=%d&_HLS_part=1", seg(5)))
		done <- result{resp.StatusCode, body, time.Now()}
	}()
	time.Sleep(150 * time.Millisecond)
	select {
	case r := <-done:
		t.Fatalf("returned before the part existed: %d", r.code)
	default:
	}
	e.publish(seg(5)*5, seg(5)*5) // part 0: still not enough
	time.Sleep(50 * time.Millisecond)
	select {
	case r := <-done:
		t.Fatalf("returned after part 0: %d", r.code)
	default:
	}
	published := time.Now()
	e.publish(seg(5)*5+1, seg(5)*5+1)
	r := <-done
	if r.code != 200 || r.at.Before(published) {
		t.Fatalf("blocking reload: %d", r.code)
	}
	if !strings.Contains(r.body, fmt.Sprintf(`URI="opus/%d.1.m4s"`, seg(5))) ||
		!strings.Contains(r.body, fmt.Sprintf(`PRELOAD-HINT:TYPE=PART,URI="opus/%d.2.m4s"`, seg(5))) {
		t.Fatalf("playlist lacks the awaited part:\n%s", r.body)
	}

	// More than two segments ahead: 400. Never arrives within the wait: 503.
	if resp, _ := e.get(e.url("rt", exp, "opus.m3u8") + fmt.Sprintf("?_HLS_msn=%d", seg(9))); resp.StatusCode != 400 {
		t.Fatalf("far ahead: %d", resp.StatusCode)
	}
	e.o.BlockTimeout = 200 * time.Millisecond
	start := time.Now()
	resp, _ = e.get(e.url("rt", exp, "opus.m3u8") + fmt.Sprintf("?_HLS_msn=%d", seg(6)))
	if resp.StatusCode != 503 || time.Since(start) < 200*time.Millisecond {
		t.Fatalf("timeout: %d after %s", resp.StatusCode, time.Since(start))
	}
}

func TestPreloadHintBlocks(t *testing.T) {
	e := newEnv(t)
	first := seg(0) * 5
	e.publish(first, first+5*5+1)
	next := first + 5*5 + 2
	e.setNow(next*400 + 100) // the hinted part is due at its end + 200 ms jitter
	u := e.url("rt", e.clock().Add(time.Minute), fmt.Sprintf("opus/%d.%d.m4s", next/5, next%5))
	done := make(chan []byte, 1)
	go func() {
		resp, body := e.get(u)
		if resp.StatusCode != 200 {
			body = ""
		}
		done <- []byte(body)
	}()
	time.Sleep(100 * time.Millisecond)
	e.publish(next, next)
	got := <-done
	want, _ := e.feed.Opus.Part(next)
	if !bytes.Equal(got, want.Data) {
		t.Fatalf("preload hint body %d bytes, want %d", len(got), len(want.Data))
	}
}

func TestOptionsPreflight(t *testing.T) {
	e := newEnv(t)
	req, _ := http.NewRequest(http.MethodOptions, e.srv.URL+"/v1/live/x/rt/y/master.m3u8", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 204 || resp.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("%d %v", resp.StatusCode, resp.Header)
	}
}
