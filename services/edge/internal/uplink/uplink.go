// Package uplink is the edge daemon's connection to ingest (contracts/edge-protocol.md): mTLS
// WebSocket, hello/welcome, an ordered send queue, acks, health, ADS-B batches, reconnect with
// jittered backoff, and backfill: it tracks every frame the cloud has not acknowledged as a
// persisted pending range, offers pending ranges on each connection, and uploads the ranges the
// cloud requests from the ring buffer.
package uplink

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/squelch/squelch/packages/edgekit/backfill"
	"github.com/squelch/squelch/packages/edgekit/proto"
)

// FrameSource is the ring buffer as the uplink sees it.
type FrameSource interface {
	Range(feedID string, fromMs, toMs int64) ([]backfill.Frame, error)
	Oldest(feedID string) (int64, bool)
	Last(feedID string) (seq uint32, startMs int64, ok bool)
}

// Config configures an uplink.
type Config struct {
	URL         string // wss://.../v1/edge?enc=...
	TLS         *tls.Config
	Encoding    proto.Encoding
	ReceiverID  string
	FWVersion   string
	ClockSource string
	Feeds       []proto.HelloFeed
	MinBackoff  time.Duration // default 1 s
	MaxBackoff  time.Duration // default 60 s
	StatePath   string        // persisted ack positions and pending ranges
	QueueFrames int           // send queue length; default 8192 (~80 s of two busy feeds)
	Ring        FrameSource
	Log         *slog.Logger

	// Health builds the health frame every HealthInterval (default 5 s).
	Health         func() proto.Health
	HealthInterval time.Duration
	// ClockOffset reports a measured clock offset (e.g. chrony); ok=false falls back to the
	// estimate from welcome.
	ClockOffset func() (ms int64, ok bool)
	OnWelcome   func(proto.Welcome)
	OnCommand   func(proto.Command)
	// PingInterval detects dead links (default 15 s).
	PingInterval time.Duration
}

// FeedStats are per-feed uplink counters.
type FeedStats struct {
	FramesSent      uint64 `json:"frames_sent"`
	FramesPending   uint64 `json:"frames_pending"` // added to pending while offline or unacked
	PendingRanges   int    `json:"pending_ranges"`
	AckedThroughMs  int64  `json:"acked_through_ms"`
	BackfillFrames  uint64 `json:"backfill_frames"`
	BackfillUploads uint64 `json:"backfill_uploads"`
}

// Stats are uplink counters for metrics and tests.
type Stats struct {
	Connected        bool                  `json:"connected"`
	Sessions         uint64                `json:"sessions"`
	DialFailures     uint64                `json:"dial_failures"`
	QueueOverflows   uint64                `json:"queue_overflows"`
	BackfillFailed   uint64                `json:"backfill_failed"`
	BackfillEmpty    uint64                `json:"backfill_empty"`
	BackfillBytes    uint64                `json:"backfill_bytes"`
	ADSBMessages     uint64                `json:"adsb_messages"`
	ClockOffsetMs    int64                 `json:"clock_offset_ms"`
	Feeds            map[string]FeedStats  `json:"feeds"`
	LastOffer        []proto.BackfillRange `json:"last_offer"`
	BackfillRequests uint64                `json:"backfill_requests"`
}

type sentFrame struct {
	seq     uint32
	startMs int64
	counter uint64
}

type feedState struct {
	// carrier, as detected at the edge
	open    bool
	rssi    float64
	traceID string
	// this session
	sentOpen bool
	sent     []sentFrame // sent and not yet acknowledged
	// persisted
	ackedThroughMs int64
	pending        backfill.Set
	stats          FeedStats
}

type session struct {
	id        uint64
	conn      *websocket.Conn
	queue     chan proto.Frame
	ctx       context.Context
	cancel    context.CancelCauseFunc
	offerMark uint64                      // counter of the last frame enqueued before the offer
	offered   map[string][]backfill.Range // ranges in the offer, until settled
	settled   bool
	requested map[string]*backfill.Set // requested and not yet uploaded
	uploads   chan proto.BackfillRequest
	adsb      []proto.ADSBMessage
	adsbEvery time.Duration
}

// Uplink is safe for concurrent use.
type Uplink struct {
	cfg  Config
	http *http.Client

	mu      sync.Mutex
	feeds   map[string]*feedState
	sess    *session
	counter uint64 // frames enqueued, across sessions
	dirty   bool
	stats   Stats
	welcome int64 // clock offset estimated at welcome
}

type persisted struct {
	Feeds map[string]persistedFeed `json:"feeds"`
}

type persistedFeed struct {
	AckedThroughMs int64            `json:"acked_through_ms"`
	Pending        []backfill.Range `json:"pending"`
}

// New creates an uplink and restores persisted state. Frames that were in the ring after the
// last persisted ack (sent but unacknowledged before a restart) become pending.
func New(cfg Config) (*Uplink, error) {
	if cfg.MinBackoff == 0 {
		cfg.MinBackoff = time.Second
	}
	if cfg.MaxBackoff == 0 {
		cfg.MaxBackoff = time.Minute
	}
	if cfg.QueueFrames == 0 {
		cfg.QueueFrames = 8192
	}
	if cfg.HealthInterval == 0 {
		cfg.HealthInterval = 5 * time.Second
	}
	if cfg.PingInterval == 0 {
		cfg.PingInterval = 15 * time.Second
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	u := &Uplink{
		cfg:   cfg,
		http:  &http.Client{Timeout: 2 * time.Minute, Transport: &http.Transport{TLSClientConfig: cfg.TLS, ForceAttemptHTTP2: true}},
		feeds: map[string]*feedState{},
	}
	for _, f := range cfg.Feeds {
		u.feeds[f.FeedID] = &feedState{}
	}
	if err := u.load(); err != nil {
		return nil, err
	}
	return u, nil
}

func (u *Uplink) load() error {
	if u.cfg.StatePath == "" {
		return nil
	}
	b, err := os.ReadFile(u.cfg.StatePath)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	var p persisted
	if len(b) > 0 {
		if err := json.Unmarshal(b, &p); err != nil {
			u.cfg.Log.Warn("uplink: state file unreadable; offering the whole ring", "path", u.cfg.StatePath, "err", err)
		}
	}
	for id, fs := range u.feeds {
		pf := p.Feeds[id]
		fs.ackedThroughMs = pf.AckedThroughMs
		for _, r := range pf.Pending {
			fs.pending.Add(r)
		}
		fs.stats.AckedThroughMs = fs.ackedThroughMs
		if u.cfg.Ring == nil {
			continue
		}
		if _, last, ok := u.cfg.Ring.Last(id); ok && last >= fs.ackedThroughMs {
			from := fs.ackedThroughMs
			if oldest, ok := u.cfg.Ring.Oldest(id); ok && oldest > from {
				from = oldest
			}
			fs.pending.Add(backfill.Range{From: from, To: last + backfill.FrameMs})
			u.dirty = true
		}
	}
	return nil
}

// SaveState writes the persisted state if it changed.
func (u *Uplink) SaveState() error {
	u.mu.Lock()
	if !u.dirty || u.cfg.StatePath == "" {
		u.mu.Unlock()
		return nil
	}
	p := persisted{Feeds: map[string]persistedFeed{}}
	for id, fs := range u.feeds {
		p.Feeds[id] = persistedFeed{AckedThroughMs: fs.ackedThroughMs, Pending: fs.pending.Ranges()}
	}
	u.dirty = false
	u.mu.Unlock()
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	tmp := u.cfg.StatePath + ".tmp"
	if err := os.MkdirAll(filepath.Dir(tmp), 0o750); err != nil {
		return err
	}
	if err := os.WriteFile(tmp, b, 0o640); err != nil {
		return err
	}
	return os.Rename(tmp, u.cfg.StatePath)
}

// ---- events from the feed pipelines

// Open reports a carrier opening at the edge.
func (u *Uplink) Open(feedID string, tsMs int64, rssi float64, traceID string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	fs := u.feeds[feedID]
	fs.open, fs.rssi, fs.traceID, fs.sentOpen = true, rssi, traceID, false
	if u.sess != nil {
		fs.sentOpen = u.enqueue(proto.CarrierOpen{FeedID: feedID, TsMs: tsMs, RSSIDBFS: rssi, TraceID: traceID})
	}
}

// Audio reports an encoded frame (already stored in the ring).
func (u *Uplink) Audio(feedID string, f backfill.Frame) {
	u.mu.Lock()
	defer u.mu.Unlock()
	fs := u.feeds[feedID]
	if u.sess != nil {
		if !fs.sentOpen { // carrier began before this connection: open it at this frame
			fs.sentOpen = u.enqueue(proto.CarrierOpen{FeedID: feedID, TsMs: f.StartMs, RSSIDBFS: fs.rssi, TraceID: fs.traceID})
		}
		if fs.sentOpen && u.enqueue(proto.Audio{FeedID: feedID, Seq: f.Seq, StartTsMs: f.StartMs, Opus: f.Opus}) {
			fs.sent = append(fs.sent, sentFrame{seq: f.Seq, startMs: f.StartMs, counter: u.counter})
			fs.stats.FramesSent++
			return
		}
	}
	fs.pending.Add(backfill.Range{From: f.StartMs, To: f.StartMs + backfill.FrameMs})
	fs.stats.FramesPending++
	u.dirty = true
}

// Close reports a carrier closing at the edge.
func (u *Uplink) Close(feedID string, tsMs int64, reason string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	fs := u.feeds[feedID]
	if u.sess != nil && fs.sentOpen {
		u.enqueue(proto.CarrierClose{FeedID: feedID, TsMs: tsMs, Reason: reason})
	}
	fs.open, fs.sentOpen = false, false
}

// ADSB queues decoded aircraft for the next batch. Dropped while disconnected (live only).
func (u *Uplink) ADSB(msgs []proto.ADSBMessage) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.sess != nil && len(u.sess.adsb) < 20*proto.MaxADSBPerFrame {
		u.sess.adsb = append(u.sess.adsb, msgs...)
	}
}

// enqueue adds a frame to the session's queue without blocking. A full queue means the link
// cannot keep up: the session is dropped and everything unacknowledged becomes backfill.
// Caller holds u.mu.
func (u *Uplink) enqueue(f proto.Frame) bool {
	s := u.sess
	select {
	case s.queue <- f:
		u.counter++
		return true
	default:
		u.stats.QueueOverflows++
		s.cancel(errors.New("send queue full"))
		return false
	}
}

// ---- connection loop

// Run connects and reconnects until ctx ends.
func (u *Uplink) Run(ctx context.Context) {
	attempt := 0
	for ctx.Err() == nil {
		start := time.Now()
		err := u.connect(ctx)
		if ctx.Err() != nil {
			return
		}
		if time.Since(start) > time.Minute {
			attempt = 0
		}
		wait := backoff(u.cfg.MinBackoff, u.cfg.MaxBackoff, attempt)
		attempt++
		u.cfg.Log.Warn("uplink: disconnected", "err", err, "retry_in", wait.Round(time.Millisecond))
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// backoff is exponential with full jitter between min and min(max, min*2^attempt).
func backoff(lo, hi time.Duration, attempt int) time.Duration {
	ceil := hi
	if attempt < 30 {
		ceil = min(hi, lo<<attempt)
	}
	if ceil <= lo {
		return lo
	}
	return lo + rand.N(ceil-lo)
}

func (u *Uplink) connect(ctx context.Context) error {
	dctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(dctx, u.cfg.URL, &websocket.DialOptions{HTTPClient: u.http})
	if err != nil {
		u.mu.Lock()
		u.stats.DialFailures++
		u.mu.Unlock()
		return err
	}
	conn.SetReadLimit(4 << 20)
	defer conn.CloseNow()

	sctx, scancel := context.WithCancelCause(ctx)
	defer scancel(nil)

	// hello -> welcome, before anything else.
	t0 := time.Now()
	if err := u.write(sctx, conn, proto.Hello{ReceiverID: u.cfg.ReceiverID, FWVersion: u.cfg.FWVersion, Feeds: u.cfg.Feeds,
		ClockSource: u.cfg.ClockSource, ClockOffsetMs: u.ClockOffsetMs()}); err != nil {
		return fmt.Errorf("hello: %w", err)
	}
	wctx, wcancel := context.WithTimeout(sctx, 10*time.Second)
	f, err := u.read(wctx, conn)
	wcancel()
	if err != nil {
		return fmt.Errorf("welcome: %w", err)
	}
	w, ok := f.(*proto.Welcome)
	if !ok {
		return fmt.Errorf("first cloud frame is %s, want welcome", f.FrameType().Name())
	}
	mid := t0.Add(time.Since(t0) / 2).UnixMilli()
	if u.cfg.OnWelcome != nil {
		u.cfg.OnWelcome(*w)
	}

	s := u.startSession(sctx, scancel, conn, *w, mid)
	defer u.endSession(s)
	u.cfg.Log.Info("uplink: connected", "session", s.id, "url", u.cfg.URL, "offered_ranges", len(u.lastOffer()))

	errc := make(chan error, 5)
	go func() { errc <- u.writer(s) }()
	go func() { errc <- u.uploader(s) }()
	go func() { errc <- u.ticker(s) }()
	go func() { errc <- u.reader(s) }()
	select {
	case err = <-errc:
	case <-sctx.Done():
		err = context.Cause(sctx)
	}
	scancel(err)
	return err
}

func (u *Uplink) lastOffer() []proto.BackfillRange {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.stats.LastOffer
}

func (u *Uplink) startSession(ctx context.Context, cancel context.CancelCauseFunc, conn *websocket.Conn, w proto.Welcome, mid int64) *session {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.welcome = mid - w.ServerTimeMs
	u.stats.Sessions++
	u.stats.Connected = true
	every := time.Duration(w.Config.ADSBBatchIntervalMs) * time.Millisecond
	if every <= 0 {
		every = time.Second
	}
	s := &session{
		id: u.stats.Sessions, conn: conn, queue: make(chan proto.Frame, u.cfg.QueueFrames), ctx: ctx, cancel: cancel,
		offered: map[string][]backfill.Range{}, requested: map[string]*backfill.Set{},
		uploads: make(chan proto.BackfillRequest, 1024), adsbEvery: every,
	}
	u.sess = s
	// Offer everything pending that the ring still holds, first in the queue.
	var offer proto.BackfillOffer
	ids := make([]string, 0, len(u.feeds))
	for id := range u.feeds {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		fs := u.feeds[id]
		if u.cfg.Ring != nil {
			if oldest, ok := u.cfg.Ring.Oldest(id); ok {
				fs.pending.TrimBefore(oldest)
			} else {
				fs.pending = backfill.Set{}
			}
		}
		for _, r := range fs.pending.Ranges() {
			offer.Ranges = append(offer.Ranges, proto.BackfillRange{FeedID: id, FromMs: r.From, ToMs: r.To})
			s.offered[id] = append(s.offered[id], r)
		}
		fs.sentOpen = false
	}
	u.stats.LastOffer = offer.Ranges
	if len(offer.Ranges) > 0 {
		u.enqueue(offer)
	}
	s.offerMark = u.counter
	if len(offer.Ranges) == 0 {
		s.settled = true
	}
	return s
}

func (u *Uplink) endSession(s *session) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.sess != s {
		return
	}
	u.sess = nil
	u.stats.Connected = false
	for _, fs := range u.feeds {
		for _, f := range fs.sent {
			fs.pending.Add(backfill.Range{From: f.startMs, To: f.startMs + backfill.FrameMs})
			fs.stats.FramesPending++
		}
		fs.sent = nil
		fs.sentOpen = false
	}
	u.dirty = true
}

func (u *Uplink) write(ctx context.Context, conn *websocket.Conn, f proto.Frame) error {
	data, text, err := proto.Encode(f, u.cfg.Encoding)
	if err != nil {
		return err
	}
	typ := websocket.MessageBinary
	if text {
		typ = websocket.MessageText
	}
	wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return conn.Write(wctx, typ, data)
}

func (u *Uplink) read(ctx context.Context, conn *websocket.Conn) (proto.Frame, error) {
	typ, data, err := conn.Read(ctx)
	if err != nil {
		return nil, err
	}
	return proto.Decode(data, typ == websocket.MessageText)
}

func (u *Uplink) writer(s *session) error {
	for {
		select {
		case <-s.ctx.Done():
			return context.Cause(s.ctx)
		case f := <-s.queue:
			if err := u.write(s.ctx, s.conn, f); err != nil {
				return fmt.Errorf("write: %w", err)
			}
		}
	}
}

func (u *Uplink) ticker(s *session) error {
	health := time.NewTicker(u.cfg.HealthInterval)
	defer health.Stop()
	adsb := time.NewTicker(s.adsbEvery)
	defer adsb.Stop()
	ping := time.NewTicker(u.cfg.PingInterval)
	defer ping.Stop()
	if u.cfg.Health != nil {
		u.sendHealth(s)
	}
	for {
		select {
		case <-s.ctx.Done():
			return context.Cause(s.ctx)
		case <-health.C:
			if u.cfg.Health != nil {
				u.sendHealth(s)
			}
		case <-adsb.C:
			u.flushADSB(s)
		case <-ping.C:
			pctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
			err := s.conn.Ping(pctx)
			cancel()
			if err != nil {
				return fmt.Errorf("ping: %w", err)
			}
		}
	}
}

func (u *Uplink) sendHealth(s *session) {
	h := u.cfg.Health()
	h.ClockOffsetMs = u.ClockOffsetMs()
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.sess == s {
		u.enqueue(h)
	}
}

func (u *Uplink) flushADSB(s *session) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.sess != s {
		return
	}
	for len(s.adsb) > 0 {
		n := min(len(s.adsb), proto.MaxADSBPerFrame)
		if !u.enqueue(proto.ADSB{Messages: append([]proto.ADSBMessage(nil), s.adsb[:n]...)}) {
			break
		}
		u.stats.ADSBMessages += uint64(n)
		s.adsb = s.adsb[n:]
	}
	s.adsb = nil
}

func (u *Uplink) reader(s *session) error {
	for {
		f, err := u.read(s.ctx, s.conn)
		if err != nil {
			if errors.Is(err, proto.ErrUnknownType) {
				u.cfg.Log.Warn("uplink: ignoring unknown cloud frame", "err", err)
				continue
			}
			return fmt.Errorf("read: %w", err)
		}
		switch m := f.(type) {
		case *proto.Ack:
			u.ack(s, *m)
		case *proto.BackfillRequest:
			u.mu.Lock()
			if s.requested[m.FeedID] == nil {
				s.requested[m.FeedID] = &backfill.Set{}
			}
			s.requested[m.FeedID].Add(backfill.Range{From: m.FromMs, To: m.ToMs})
			u.stats.BackfillRequests++
			u.mu.Unlock()
			select {
			case s.uploads <- *m:
			default:
				u.cfg.Log.Warn("uplink: too many backfill requests; dropping", "upload_id", m.UploadID)
			}
		case *proto.Command:
			if u.cfg.OnCommand != nil {
				u.cfg.OnCommand(*m)
			}
		case *proto.Welcome:
			if u.cfg.OnWelcome != nil {
				u.cfg.OnWelcome(*m) // config refresh
			}
		default:
			u.cfg.Log.Warn("uplink: unexpected cloud frame", "type", f.FrameType().Name())
		}
	}
}

// ack drops acknowledged frames and, once the cloud has acknowledged audio sent after the
// offer, settles offered ranges it did not request (the cloud has them).
func (u *Uplink) ack(s *session, a proto.Ack) {
	u.mu.Lock()
	defer u.mu.Unlock()
	fs := u.feeds[a.FeedID]
	if fs == nil || u.sess != s || len(fs.sent) == 0 {
		return
	}
	n := 0
	if d := a.ThroughSeq - fs.sent[0].seq; d < 1<<31 { // uint32 distance, wrap-aware
		n = min(int(d)+1, len(fs.sent))
	}
	if n == 0 {
		return
	}
	last := fs.sent[n-1]
	fs.sent = fs.sent[n:]
	fs.ackedThroughMs = last.startMs + backfill.FrameMs
	fs.stats.AckedThroughMs = fs.ackedThroughMs
	u.dirty = true
	if !s.settled && last.counter > s.offerMark {
		s.settled = true
		for id, ranges := range s.offered {
			f := u.feeds[id]
			for _, r := range ranges {
				f.pending.Remove(r)
			}
			if req := s.requested[id]; req != nil {
				for _, r := range req.Ranges() {
					f.pending.Add(r)
				}
			}
		}
	}
}

func (u *Uplink) uploader(s *session) error {
	for {
		select {
		case <-s.ctx.Done():
			return context.Cause(s.ctx)
		case rq := <-s.uploads:
			if err := u.serveBackfill(s, rq); err != nil {
				u.mu.Lock()
				u.stats.BackfillFailed++
				u.mu.Unlock()
				u.cfg.Log.Warn("uplink: backfill failed", "upload_id", rq.UploadID, "feed_id", rq.FeedID, "from_ms", rq.FromMs, "to_ms", rq.ToMs, "err", err)
			}
		}
	}
}

func (u *Uplink) serveBackfill(s *session, rq proto.BackfillRequest) error {
	if u.feeds[rq.FeedID] == nil {
		return fmt.Errorf("unknown feed %s", rq.FeedID)
	}
	frames, err := u.cfg.Ring.Range(rq.FeedID, rq.FromMs, rq.ToMs)
	if err != nil {
		return err
	}
	done := proto.BackfillDone{UploadID: rq.UploadID, FeedID: rq.FeedID, FromMs: rq.FromMs, ToMs: rq.ToMs}
	if len(frames) == 0 {
		sum := sha256.Sum256(nil)
		done.SHA256 = hex.EncodeToString(sum[:])
	} else {
		file, err := backfill.Build(rq.FeedID, frames)
		if err != nil {
			return err
		}
		if err := u.put(s.ctx, rq.PutURL, file); err != nil {
			return err
		}
		sum := sha256.Sum256(file)
		done.Bytes, done.SHA256 = int64(len(file)), hex.EncodeToString(sum[:])
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.sess != s || !u.enqueue(done) {
		return errors.New("session ended before backfill_done")
	}
	rg := backfill.Range{From: rq.FromMs, To: rq.ToMs}
	fs := u.feeds[rq.FeedID]
	fs.pending.Remove(rg)
	if req := s.requested[rq.FeedID]; req != nil {
		req.Remove(rg)
	}
	u.dirty = true
	if len(frames) == 0 {
		u.stats.BackfillEmpty++
	} else {
		fs.stats.BackfillUploads++
		fs.stats.BackfillFrames += uint64(len(frames))
		u.stats.BackfillBytes += uint64(done.Bytes)
	}
	u.cfg.Log.Info("uplink: backfill uploaded", "upload_id", rq.UploadID, "feed_id", rq.FeedID, "from_ms", rq.FromMs, "to_ms", rq.ToMs, "frames", len(frames), "bytes", done.Bytes)
	return nil
}

// put uploads with up to 3 attempts while the presigned URL is valid.
func (u *Uplink) put(ctx context.Context, url string, body []byte) error {
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(1<<attempt) * time.Second):
			}
		}
		var req *http.Request
		req, err = http.NewRequestWithContext(ctx, http.MethodPut, url, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "audio/ogg")
		req.ContentLength = int64(len(body))
		var resp *http.Response
		resp, err = u.http.Do(req)
		if err != nil {
			continue
		}
		resp.Body.Close()
		if resp.StatusCode/100 == 2 {
			return nil
		}
		err = fmt.Errorf("upload: HTTP %d", resp.StatusCode)
		if resp.StatusCode/100 == 4 && resp.StatusCode != http.StatusRequestTimeout && resp.StatusCode != http.StatusTooManyRequests {
			return err // expired or rejected URL: retrying will not help
		}
	}
	return err
}

// ClockOffsetMs is the measured offset if available, else the estimate from the last welcome.
func (u *Uplink) ClockOffsetMs() int64 {
	if u.cfg.ClockOffset != nil {
		if ms, ok := u.cfg.ClockOffset(); ok {
			return ms
		}
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.welcome
}

// Connected reports whether a session is up.
func (u *Uplink) Connected() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.sess != nil
}

// Stats returns a copy of the counters.
func (u *Uplink) Stats() Stats {
	u.mu.Lock()
	defer u.mu.Unlock()
	st := u.stats
	st.ClockOffsetMs = u.welcome
	st.LastOffer = append([]proto.BackfillRange(nil), u.stats.LastOffer...)
	st.Feeds = map[string]FeedStats{}
	for id, fs := range u.feeds {
		f := fs.stats
		f.PendingRanges = fs.pending.Len()
		st.Feeds[id] = f
	}
	return st
}

// Pending returns a feed's unsettled ranges.
func (u *Uplink) Pending(feedID string) []backfill.Range {
	u.mu.Lock()
	defer u.mu.Unlock()
	if fs := u.feeds[feedID]; fs != nil {
		return fs.pending.Ranges()
	}
	return nil
}
