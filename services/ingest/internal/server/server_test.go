package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/squelch/squelch/packages/edgekit/backfill"
	"github.com/squelch/squelch/packages/edgekit/devpki"
	"github.com/squelch/squelch/packages/edgekit/livestream"
	"github.com/squelch/squelch/packages/edgekit/proto"
	"github.com/squelch/squelch/services/ingest/internal/bus"
	"github.com/squelch/squelch/services/ingest/internal/health"
	"github.com/squelch/squelch/services/ingest/internal/hub"
	"github.com/squelch/squelch/services/ingest/internal/lease"
	"github.com/squelch/squelch/services/ingest/internal/objstore"
	"github.com/squelch/squelch/services/ingest/internal/store"
	"github.com/squelch/squelch/services/ingest/internal/writer"
)

const (
	site      = "ksfo-sim-01"
	feedA     = "30000000-0000-7000-8000-000000000001"
	feedPend  = "30000000-0000-7000-8000-000000000002"
	feedOff   = "30000000-0000-7000-8000-000000000003"
	token     = "internal-token-for-tests"
	offsetMs  = 40
	testStart = int64(1_765_300_000_000)
)

type env struct {
	t      *testing.T
	st     *store.Mem
	obj    *objstore.Mem
	busMem *bus.Mem
	leases *lease.Mem
	srv    *Server
	hub    *hub.Hub
	w      *writer.Writer
	ts     *httptest.Server
	live   *httptest.Server
	health *health.Tracker
	skew   atomic.Int64 // tracker clock offset (ns)
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, st: store.NewMem(), obj: objstore.NewMem(), busMem: &bus.Mem{}, leases: lease.NewMem()}
	rid := devpki.Receivers[site]
	e.st.Receivers[devpki.Receiver(site).Fingerprint()] = store.Receiver{ID: rid, SiteName: site, Status: "active"}
	e.st.FeedsByRecv[rid] = []store.Feed{{ID: feedA, LegalStatus: "live"}, {ID: feedPend, LegalStatus: "pending_legal"}, {ID: feedOff, LegalStatus: "disabled"}}

	pub := bus.NewPublisher(e.busMem, 1000, nil)
	e.w = writer.New(e.st, e.obj, pub, nil, nil)
	e.w.MinRetry = time.Millisecond
	tracker := health.New(func(s store.FeedStatus) { _ = e.st.UpsertFeedStatus(context.Background(), s) },
		func() time.Time { return time.Now().Add(time.Duration(e.skew.Load())) })
	e.health = tracker
	e.hub = hub.New(token, func(id string) bool { return e.srv.Owns(id) }, nil)

	e.ts = httptest.NewUnstartedServer(nil)
	tc := devpki.ServerTLS()
	tc.ClientAuth = tls.RequireAndVerifyClientCert
	e.ts.TLS = tc
	e.srv = New(Config{
		Store: e.st, Leases: e.leases.For("ingest-a", "http://ingest-a"), Writer: e.w, Hub: e.hub, Health: tracker,
		Bus: pub, Uploads: &MemUploads{}, UploadSecret: []byte("upload-secret"), AckInterval: 20 * time.Millisecond,
	})
	e.ts.Config.Handler = e.srv.Handler()
	e.ts.StartTLS()
	e.srv.cfg.PublicURL = e.ts.URL
	mux := http.NewServeMux()
	mux.Handle("GET /internal/v1/feeds/{feed_id}/live", e.hub)
	e.live = httptest.NewServer(mux)
	t.Cleanup(func() {
		e.ts.Close()
		e.live.Close()
		e.srv.Wait()
		e.w.Close(2 * time.Second)
		pub.Close(time.Second)
	})
	return e
}

func (e *env) client(siteName string) *http.Client {
	tc := devpki.ClientTLS(siteName)
	return &http.Client{Transport: &http.Transport{TLSClientConfig: tc}, Timeout: 10 * time.Second}
}

// edge is a minimal protocol client (JSON encoding).
type edge struct {
	t    *testing.T
	conn *websocket.Conn
	in   chan proto.Frame
	errc chan error
}

func (e *env) dial(siteName string) (*edge, *http.Response, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	url := "wss" + strings.TrimPrefix(e.ts.URL, "https") + "/v1/edge?enc=json"
	conn, resp, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPClient: e.client(siteName)})
	if err != nil {
		return nil, resp, err
	}
	ed := &edge{t: e.t, conn: conn, in: make(chan proto.Frame, 256), errc: make(chan error, 1)}
	go func() {
		for {
			typ, data, err := conn.Read(context.Background())
			if err != nil {
				ed.errc <- err
				close(ed.in)
				return
			}
			f, err := proto.Decode(data, typ == websocket.MessageText)
			if err != nil {
				ed.errc <- err
				close(ed.in)
				return
			}
			ed.in <- f
		}
	}()
	e.t.Cleanup(func() { _ = conn.CloseNow() })
	return ed, resp, nil
}

func (ed *edge) send(f proto.Frame) {
	ed.t.Helper()
	data, text, err := proto.Encode(f, proto.JSON)
	if err != nil {
		ed.t.Fatal(err)
	}
	typ := websocket.MessageBinary
	if text {
		typ = websocket.MessageText
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := ed.conn.Write(ctx, typ, data); err != nil {
		ed.t.Fatalf("send %T: %v", f, err)
	}
}

// next returns the next cloud frame of type T, skipping others.
func next[T proto.Frame](ed *edge, timeout time.Duration) (T, error) {
	var zero T
	deadline := time.After(timeout)
	for {
		select {
		case f, ok := <-ed.in:
			if !ok {
				return zero, <-ed.errc
			}
			if v, ok := f.(T); ok {
				return v, nil
			}
		case <-deadline:
			return zero, fmt.Errorf("timed out waiting for %T", zero)
		}
	}
}

func (ed *edge) hello(feeds ...string) {
	ed.t.Helper()
	h := proto.Hello{ReceiverID: devpki.Receivers[site], FWVersion: "test", ClockSource: "gps", ClockOffsetMs: offsetMs}
	for _, f := range feeds {
		h.Feeds = append(h.Feeds, proto.HelloFeed{FeedID: f, FrequencyKHz: 120500})
	}
	ed.send(h)
	if _, err := next[*proto.Welcome](ed, 5*time.Second); err != nil {
		ed.t.Fatal(err)
	}
}

func opusFrame(i int) []byte { return []byte{0xf8, 0xff, 0xfe, byte(i), byte(i >> 8)} }

// carrier sends one carrier of n frames starting at seq/startMs (receiver time).
func (ed *edge) carrier(feed string, seq uint32, startMs int64, n int) {
	ed.send(proto.CarrierOpen{FeedID: feed, TsMs: startMs, TraceID: strings.Repeat("ab", 16)})
	for i := range n {
		ed.send(proto.Audio{FeedID: feed, Seq: seq + uint32(i), StartTsMs: startMs + int64(i)*backfill.FrameMs, Opus: opusFrame(i)})
	}
	ed.send(proto.CarrierClose{FeedID: feed, TsMs: startMs + int64(n)*backfill.FrameMs, Reason: proto.CloseSquelch})
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestLiveCarrierStoredAckedAndPublished(t *testing.T) {
	e := newEnv(t)
	ed, _, err := e.dial(site)
	if err != nil {
		t.Fatal(err)
	}
	ed.hello(feedA, feedPend)
	ed.carrier(feedA, 100, testStart, 50)

	ack, err := next[*proto.Ack](ed, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if ack.FeedID != feedA || ack.ThroughSeq != 149 {
		t.Fatalf("ack = %+v, want feed A through 149", ack)
	}
	txs := e.st.List(feedA)
	if len(txs) != 1 {
		t.Fatalf("transmissions = %d, want 1", len(txs))
	}
	tx := txs[0]
	if tx.Source != "live" || tx.Frames != 50 || tx.StartMs != testStart-offsetMs || tx.EndMs != testStart-offsetMs+1000 {
		t.Fatalf("transmission = %+v", tx)
	}
	if tx.ID != writer.TxID(feedA, tx.StartMs) || tx.TraceID != strings.Repeat("ab", 16) {
		t.Fatalf("id/trace = %s/%s", tx.ID, tx.TraceID)
	}
	if _, ok := e.obj.Object(writer.ObjectKey(feedA, tx.ID, tx.StartMs)); !ok {
		t.Fatal("audio object missing")
	}
	waitFor(t, "transmissions.closed", func() bool { return len(e.busMem.Topic(bus.TopicTransmissionsClosed)) == 1 })
	msg := e.busMem.Topic(bus.TopicTransmissionsClosed)[0]
	var got map[string]any
	if err := json.Unmarshal(msg.Value, &got); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"schema_version", "transmission_id", "feed_id", "start_ts", "end_ts", "audio_uri", "source"} {
		if _, ok := got[k]; !ok {
			t.Errorf("transmissions.closed lacks %q", k)
		}
	}
	if msg.Key != feedA || msg.TraceID != tx.TraceID {
		t.Fatalf("key/trace = %s/%s", msg.Key, msg.TraceID)
	}
	if !e.srv.Owns(feedA) || e.srv.Owns(feedOff) {
		t.Fatal("ownership: want feed A owned and disabled feed not owned")
	}
}

func TestLiveStreamFanOut(t *testing.T) {
	e := newEnv(t)
	ed, _, err := e.dial(site)
	if err != nil {
		t.Fatal(err)
	}
	ed.hello(feedA)

	// Unauthorized and unowned requests.
	req, _ := http.NewRequest(http.MethodGet, e.live.URL+livestream.Path(feedA), nil)
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no token: %v %v", resp, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, _, err := livestream.Dial(ctx, http.DefaultClient, e.live.URL, feedOff, token); !errors.Is(err, livestream.ErrNotOwner) {
		t.Fatalf("unowned feed: err = %v, want ErrNotOwner", err)
	}

	// Mid-carrier join gets a synthetic open, then audio and close; never backfill.
	ed.send(proto.CarrierOpen{FeedID: feedA, TsMs: testStart, TraceID: strings.Repeat("cd", 16)})
	ed.send(proto.Audio{FeedID: feedA, Seq: 1, StartTsMs: testStart, Opus: opusFrame(1)})
	time.Sleep(100 * time.Millisecond)
	rd, closer, err := livestream.Dial(ctx, http.DefaultClient, e.live.URL, feedA, token)
	if err != nil {
		t.Fatal(err)
	}
	defer closer.Close()
	ed.send(proto.Audio{FeedID: feedA, Seq: 2, StartTsMs: testStart + 20, Opus: opusFrame(2)})
	ed.send(proto.CarrierClose{FeedID: feedA, TsMs: testStart + 40})

	var kinds []livestream.Kind
	for len(kinds) < 3 {
		rec, err := rd.Next()
		if err != nil {
			t.Fatal(err)
		}
		if rec.Kind == livestream.Heartbeat {
			continue
		}
		kinds = append(kinds, rec.Kind)
		if rec.Kind == livestream.Open && string(rec.Payload) != strings.Repeat("cd", 16) {
			t.Fatalf("open payload = %q", rec.Payload)
		}
		if rec.Kind == livestream.Audio && rec.Seq != 2 {
			t.Fatalf("audio seq = %d, want 2", rec.Seq)
		}
	}
	if kinds[0] != livestream.Open || kinds[1] != livestream.Audio || kinds[2] != livestream.Close {
		t.Fatalf("kinds = %v", kinds)
	}
}

func TestBackfillRequestsExactlyMissingRangesAndStoresUpload(t *testing.T) {
	e := newEnv(t)
	ed, _, err := e.dial(site)
	if err != nil {
		t.Fatal(err)
	}
	ed.hello(feedA)
	// Live audio covers [start+2000, start+3000) receiver time.
	ed.carrier(feedA, 200, testStart+2000, 50)
	if _, err := next[*proto.Ack](ed, 5*time.Second); err != nil {
		t.Fatal(err)
	}

	// Offer [start, start+5000): missing [start, start+2000) and [start+3000, start+5000).
	ed.send(proto.BackfillOffer{Ranges: []proto.BackfillRange{{FeedID: feedA, FromMs: testStart, ToMs: testStart + 5000}}})
	var reqs []*proto.BackfillRequest
	for range 2 {
		r, err := next[*proto.BackfillRequest](ed, 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		reqs = append(reqs, r)
	}
	want := [][2]int64{{testStart, testStart + 2000}, {testStart + 3000, testStart + 5000}}
	for i, r := range reqs {
		if r.FromMs != want[i][0] || r.ToMs != want[i][1] {
			t.Fatalf("request %d = [%d,%d), want %v", i, r.FromMs, r.ToMs, want[i])
		}
	}

	// Upload the first range: 100 frames (seq 100..199), then backfill_done.
	var frames []backfill.Frame
	for i := range 100 {
		frames = append(frames, backfill.Frame{Seq: 100 + uint32(i), StartMs: testStart + int64(i)*20, Opus: opusFrame(i)})
	}
	body, err := backfill.Build(feedA, frames)
	if err != nil {
		t.Fatal(err)
	}
	put := func(u string, b []byte, client *http.Client) int {
		req, _ := http.NewRequest(http.MethodPut, u, bytes.NewReader(b))
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := put(reqs[0].PutURL+"x", body, e.client(site)); code != http.StatusForbidden {
		t.Fatalf("tampered signature: %d, want 403", code)
	}
	if code := put(reqs[0].PutURL, body, e.client("kjfk-sim-01")); code != http.StatusForbidden && code != http.StatusNotFound {
		t.Fatalf("other receiver: %d, want 403/404", code)
	}
	if code := put(reqs[1].PutURL, body, e.client(site)); code != http.StatusUnprocessableEntity {
		t.Fatalf("frames outside the range: %d, want 422", code)
	}
	// Watch the relay's live stream while the backfill is stored: it must carry no audio.
	lctx, lcancel := context.WithCancel(context.Background())
	defer lcancel()
	rd, lcloser, err := livestream.Dial(lctx, http.DefaultClient, e.live.URL, feedA, token)
	if err != nil {
		t.Fatal(err)
	}
	defer lcloser.Close()
	if code := put(reqs[0].PutURL, body, e.client(site)); code != http.StatusOK {
		t.Fatalf("upload: %d, want 200", code)
	}
	for range 2 { // two heartbeats (~2 s) with nothing else in between
		rec, err := rd.Next()
		if err != nil {
			t.Fatal(err)
		}
		if rec.Kind != livestream.Heartbeat {
			t.Fatalf("live stream carried %v during backfill; backfill must never be relayed", rec.Kind)
		}
	}
	sum := sha256.Sum256(body)
	ed.send(proto.BackfillDone{UploadID: reqs[0].UploadID, FeedID: feedA, FromMs: reqs[0].FromMs, ToMs: reqs[0].ToMs,
		Bytes: int64(len(body)), SHA256: hex.EncodeToString(sum[:])})

	var live, bf int
	for _, tx := range e.st.List(feedA) {
		switch tx.Source {
		case "live":
			live += tx.Frames
		case "backfill":
			bf += tx.Frames
			if tx.StartMs != testStart-offsetMs {
				t.Fatalf("backfill start = %d, want %d", tx.StartMs, testStart-offsetMs)
			}
		}
	}
	if live != 50 || bf != 100 {
		t.Fatalf("frames live=%d backfill=%d, want 50/100", live, bf)
	}

	// A re-offer now asks only for the remaining hole.
	ed.send(proto.BackfillOffer{Ranges: []proto.BackfillRange{{FeedID: feedA, FromMs: testStart, ToMs: testStart + 5000}}})
	r, err := next[*proto.BackfillRequest](ed, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if r.FromMs != testStart+3000 || r.ToMs != testStart+5000 {
		t.Fatalf("re-offer request = [%d,%d)", r.FromMs, r.ToMs)
	}
}

func TestBackfillChunkedTo30Minutes(t *testing.T) {
	e := newEnv(t)
	ed, _, err := e.dial(site)
	if err != nil {
		t.Fatal(err)
	}
	ed.hello(feedA)
	ed.send(proto.BackfillOffer{Ranges: []proto.BackfillRange{{FeedID: feedA, FromMs: testStart, ToMs: testStart + 70*60_000}}})
	var got [][2]int64
	for range 3 {
		r, err := next[*proto.BackfillRequest](ed, 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, [2]int64{r.FromMs - testStart, r.ToMs - testStart})
	}
	want := [][2]int64{{0, 1_800_000}, {1_800_000, 3_600_000}, {3_600_000, 4_200_000}}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("chunks = %v, want %v", got, want)
		}
	}
}

func TestLeaseConflictCloses4409(t *testing.T) {
	e := newEnv(t)
	if ok, _ := e.leases.For("ingest-b", "http://ingest-b").Acquire(context.Background(), feedA); !ok {
		t.Fatal("setup: acquire")
	}
	ed, _, err := e.dial(site)
	if err != nil {
		t.Fatal(err)
	}
	ed.send(proto.Hello{ReceiverID: devpki.Receivers[site], Feeds: []proto.HelloFeed{{FeedID: feedA}}})
	_, err = next[*proto.Welcome](ed, 5*time.Second)
	if websocket.CloseStatus(err) != StatusFeedOwned {
		t.Fatalf("close = %v, want 4409", err)
	}
	if e.srv.Owns(feedA) {
		t.Fatal("feed owned after conflict")
	}
}

func TestUnknownCertificateRejected(t *testing.T) {
	e := newEnv(t)
	_, resp, err := e.dial("kjfk-sim-01") // valid CA, not registered in the store
	if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("dial unknown receiver: resp=%v err=%v, want 403", resp, err)
	}
}

func TestHelloMustMatchCertificate(t *testing.T) {
	e := newEnv(t)
	ed, _, err := e.dial(site)
	if err != nil {
		t.Fatal(err)
	}
	ed.send(proto.Hello{ReceiverID: devpki.Receivers["kjfk-sim-01"]})
	_, err = next[*proto.Welcome](ed, 5*time.Second)
	if websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("close = %v, want policy violation", err)
	}
}

func TestStorageFailureClosesWithoutAck(t *testing.T) {
	e := newEnv(t)
	e.w.Retries = 2
	e.obj.Fail = func(string) error { return errors.New("s3 down") }
	ed, _, err := e.dial(site)
	if err != nil {
		t.Fatal(err)
	}
	ed.hello(feedA)
	ed.carrier(feedA, 1, testStart, 10)
	_, err = next[*proto.Ack](ed, 5*time.Second)
	if websocket.CloseStatus(err) != websocket.StatusInternalError {
		t.Fatalf("got %v, want close 1011 and no ack", err)
	}
}

func TestADSBBlockedDropped(t *testing.T) {
	e := newEnv(t)
	e.st.Blocked["abc123"] = true
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.srv.Run(ctx)
	waitFor(t, "block list", func() bool { return (*e.srv.blocked.Load())["abc123"] })

	ed, _, err := e.dial(site)
	if err != nil {
		t.Fatal(err)
	}
	ed.hello(feedA)
	ed.send(proto.ADSB{Messages: []proto.ADSBMessage{
		{Icao24: "ABC123", TsMs: testStart, Lat: 37.6, Lon: -122.4},
		{Icao24: "a1b2c3", TsMs: testStart, Lat: 37.6, Lon: -122.4},
		{Icao24: "zzz", TsMs: testStart},
	}})
	waitFor(t, "positions.raw", func() bool { return len(e.busMem.Topic(bus.TopicPositionsRaw)) == 1 })
	time.Sleep(50 * time.Millisecond)
	msgs := e.busMem.Topic(bus.TopicPositionsRaw)
	if len(msgs) != 1 || msgs[0].Key != "a1b2c3" {
		t.Fatalf("positions = %+v", msgs)
	}
	var p map[string]any
	_ = json.Unmarshal(msgs[0].Value, &p)
	if p["ts"] != time.UnixMilli(testStart-offsetMs).UTC().Format(writer.TimeFormat) || p["source"] != "own" {
		t.Fatalf("payload = %v", p)
	}
}

func TestSessionEndReleasesLeaseAndGoesOffline(t *testing.T) {
	e := newEnv(t)
	ed, _, err := e.dial(site)
	if err != nil {
		t.Fatal(err)
	}
	ed.hello(feedA)
	// A carrier left open is stored when the session ends.
	ed.send(proto.CarrierOpen{FeedID: feedA, TsMs: testStart})
	for i := range 5 {
		ed.send(proto.Audio{FeedID: feedA, Seq: uint32(i), StartTsMs: testStart + int64(i)*20, Opus: opusFrame(i)})
	}
	time.Sleep(50 * time.Millisecond)
	_ = ed.conn.Close(websocket.StatusNormalClosure, "bye")
	waitFor(t, "lease release", func() bool {
		_, ok, _ := e.leases.For("x", "").Owner(context.Background(), feedA)
		return !ok && !e.srv.Owns(feedA)
	})
	if txs := e.st.List(feedA); len(txs) != 1 || txs[0].Frames != 5 {
		t.Fatalf("partial carrier not stored: %+v", txs)
	}
	if s, _ := e.st.State(feedA); s.State != "live" {
		t.Fatalf("state before timeout = %q, want live", s.State)
	}
	e.skew.Store(int64(health.OfflineAfter + time.Second))
	e.health.Tick()
	if s, _ := e.st.State(feedA); s.State != "offline" {
		t.Fatalf("state after %v without packets = %q, want offline", health.OfflineAfter, s.State)
	}
}
