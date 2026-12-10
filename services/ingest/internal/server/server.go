// Package server terminates edge sessions (contracts/edge-protocol.md): mTLS receiver auth by
// certificate fingerprint, one ingest owner per feed (Redis lease), live fan-out to the relay,
// durable transmission writes with acks only for stored audio, backfill requests for exactly the
// missing sub-ranges, backfill uploads, feed health and ADS-B forwarding.
package server

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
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
	"github.com/squelch/squelch/services/ingest/internal/metrics"
	"github.com/squelch/squelch/services/ingest/internal/store"
	"github.com/squelch/squelch/services/ingest/internal/writer"
)

const (
	helloTimeout     = 10 * time.Second
	maxCarrierFrames = 120_000 / backfill.FrameMs // flush a carrier that never closes every 120 s
	maxBackfillChunk = 30 * 60 * 1000             // one backfill_request covers at most 30 min
	maxUploadBytes   = 64 << 20
	emptySHA         = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	// StatusFeedOwned closes a session whose feed is owned by another instance; the edge
	// reconnects with backoff, by which time the old owner's lease has expired or moved.
	StatusFeedOwned websocket.StatusCode = 4409
)

var (
	traceRe = regexp.MustCompile(`^[0-9a-f]{32}$`)
	icaoRe  = regexp.MustCompile(`^[0-9a-f]{6}$`)
)

// Config wires the server.
type Config struct {
	Store        store.Store
	Leases       lease.Leaser
	Writer       *writer.Writer
	Hub          *hub.Hub
	Health       *health.Tracker
	Bus          *bus.Publisher
	Uploads      Uploads
	PublicURL    string // https base of the edge listener (put_url)
	UploadSecret []byte
	AckInterval  time.Duration
	Log          *slog.Logger
}

// Server handles the edge listener.
type Server struct {
	cfg      Config
	log      *slog.Logger
	mu       sync.Mutex
	sessions map[string]*session // receiver id -> session on this instance
	owned    map[string]*session // feed id -> session holding its lease
	blocked  atomic.Pointer[map[string]bool]
	wg       sync.WaitGroup
}

// New returns a server.
func New(cfg Config) *Server {
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	if cfg.AckInterval == 0 {
		cfg.AckInterval = 2 * time.Second
	}
	s := &Server{cfg: cfg, log: cfg.Log, sessions: map[string]*session{}, owned: map[string]*session{}}
	empty := map[string]bool{}
	s.blocked.Store(&empty)
	return s
}

// Owns reports whether this instance currently holds the feed's lease (hub, health).
func (s *Server) Owns(feedID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.owned[feedID] != nil
}

// Handler is the edge listener's mux (serve it with TLS that requires client certs).
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/edge", s.handleEdge)
	mux.HandleFunc("PUT /v1/edge/upload/{id}", s.handleUpload)
	return mux
}

// Run refreshes the block list every minute until ctx ends.
func (s *Server) Run(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		if b, err := s.cfg.Store.BlockedICAO(ctx); err != nil {
			s.log.Error("block list refresh failed; keeping the previous list", "err", err)
		} else {
			s.blocked.Store(&b)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Wait waits for sessions to finish cleanup after their connections close.
func (s *Server) Wait() { s.wg.Wait() }

func fingerprint(r *http.Request) (string, bool) {
	if r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
		return "", false
	}
	return devpki.Fingerprint(r.TLS.PeerCertificates[0].Raw), true
}

func (s *Server) receiver(r *http.Request) (store.Receiver, int, error) {
	fp, ok := fingerprint(r)
	if !ok {
		return store.Receiver{}, http.StatusUnauthorized, errors.New("client certificate required")
	}
	rc, err := s.cfg.Store.ReceiverByFingerprint(r.Context(), fp)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return rc, http.StatusForbidden, errors.New("unknown receiver certificate")
	case err != nil:
		return rc, http.StatusServiceUnavailable, err
	case rc.Status == "revoked":
		return rc, http.StatusForbidden, errors.New("receiver revoked")
	}
	return rc, 0, nil
}

// ---- session

type feedState struct {
	id       string
	accepted bool // declared, belongs to the receiver, not disabled
	open     bool
	traceID  string
	carrier  []backfill.Frame
	seen     bool
	lastSeq  uint32
	// durable is the highest seq stored (acks never run ahead of storage).
	durable, acked     uint32
	hasDurable, hasAck bool
}

type session struct {
	s        *Server
	rc       store.Receiver
	conn     *websocket.Conn
	enc      proto.Encoding
	log      *slog.Logger
	wmu      sync.Mutex
	mu       sync.Mutex // feeds' durable/acked fields
	feeds    map[string]*feedState
	offsetMs atomic.Int64
	cancel   context.CancelCauseFunc
	done     chan struct{}
	lastSeen time.Time
}

func (s *Server) handleEdge(w http.ResponseWriter, r *http.Request) {
	rc, code, err := s.receiver(r)
	if err != nil {
		metrics.SessionsTotal.WithLabelValues("rejected").Inc()
		s.log.Warn("edge rejected", "err", err, "remote", r.RemoteAddr)
		http.Error(w, err.Error(), code)
		return
	}
	enc, err := proto.ParseEncoding(r.URL.Query().Get("enc"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	conn.SetReadLimit(4 << 20)
	s.wg.Add(1)
	defer s.wg.Done()
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	ss := &session{s: s, rc: rc, conn: conn, enc: enc, feeds: map[string]*feedState{}, cancel: cancel, done: make(chan struct{}),
		log: s.log.With("receiver_id", rc.ID, "site", rc.SiteName)}
	metrics.Sessions.Inc()
	defer metrics.Sessions.Dec()
	err = ss.serve(ctx)
	ss.log.Info("edge session ended", "err", err)
	_ = conn.CloseNow()
}

func (ss *session) send(ctx context.Context, f proto.Frame) error {
	data, text, err := proto.Encode(f, ss.enc)
	if err != nil {
		return err
	}
	typ := websocket.MessageBinary
	if text {
		typ = websocket.MessageText
	}
	ss.wmu.Lock()
	defer ss.wmu.Unlock()
	wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return ss.conn.Write(wctx, typ, data)
}

func (ss *session) read(ctx context.Context) (proto.Frame, error) {
	typ, data, err := ss.conn.Read(ctx)
	if err != nil {
		return nil, err
	}
	f, err := proto.Decode(data, typ == websocket.MessageText)
	if err != nil {
		return nil, fmt.Errorf("undecodable frame: %w", err)
	}
	if !f.FrameType().FromEdge() {
		return nil, fmt.Errorf("edge sent cloud frame %s", f.FrameType().Name())
	}
	metrics.Frames.WithLabelValues(f.FrameType().Name()).Inc()
	return f, nil
}

func (ss *session) closeWith(code websocket.StatusCode, reason string) {
	_ = ss.conn.Close(code, reason)
}

// fail ends the session from outside the read loop: the close frame goes out before the
// session context is cancelled (cancelling first would drop the connection without a status).
// It runs asynchronously so writer workers never wait on the close handshake.
func (ss *session) fail(code websocket.StatusCode, reason string, err error) {
	go func() {
		ss.closeWith(code, reason)
		ss.cancel(err)
	}()
}

func (ss *session) serve(ctx context.Context) error {
	s := ss.s
	hctx, hcancel := context.WithTimeout(ctx, helloTimeout)
	f, err := ss.read(hctx)
	hcancel()
	if err != nil {
		return err
	}
	hello, ok := f.(*proto.Hello)
	if !ok {
		ss.closeWith(websocket.StatusPolicyViolation, "hello must be the first frame")
		return errors.New("first frame is not hello")
	}
	if hello.ReceiverID != ss.rc.ID {
		ss.closeWith(websocket.StatusPolicyViolation, "receiver_id does not match the certificate")
		return fmt.Errorf("hello receiver_id %s, certificate is %s", hello.ReceiverID, ss.rc.ID)
	}
	ss.offsetMs.Store(hello.ClockOffsetMs)
	if abs(hello.ClockOffsetMs) > 500 {
		ss.log.Warn("receiver clock offset over 500 ms", "clock_offset_ms", hello.ClockOffsetMs)
	}

	// One session per receiver: the newest wins, after the old one has stored its audio and
	// released its leases.
	s.mu.Lock()
	prev := s.sessions[ss.rc.ID]
	s.sessions[ss.rc.ID] = ss
	s.mu.Unlock()
	if prev != nil {
		prev.fail(websocket.StatusGoingAway, "replaced by a new session", errors.New("replaced by a new session"))
		select {
		case <-prev.done:
		case <-time.After(30 * time.Second):
		}
	}
	defer ss.cleanup()

	feeds, err := s.cfg.Store.Feeds(ctx, ss.rc.ID)
	if err != nil {
		ss.closeWith(websocket.StatusTryAgainLater, "database unavailable")
		return err
	}
	legal := map[string]string{}
	for _, fd := range feeds {
		legal[fd.ID] = fd.LegalStatus
	}
	var owned []string
	for _, hf := range hello.Feeds {
		st := &feedState{id: hf.FeedID}
		ss.feeds[hf.FeedID] = st
		switch status, known := legal[hf.FeedID]; {
		case !known:
			ss.log.Warn("hello lists a feed not assigned to this receiver; ignoring it", "feed_id", hf.FeedID)
			continue
		case status == "disabled":
			ss.log.Info("feed disabled (kill switch); its audio is dropped", "feed_id", hf.FeedID)
			continue
		}
		ok, err := s.cfg.Leases.Acquire(ctx, hf.FeedID)
		if err != nil {
			ss.closeWith(websocket.StatusTryAgainLater, "lease store unavailable")
			return err
		}
		if !ok {
			metrics.LeaseConflicts.Inc()
			ss.closeWith(StatusFeedOwned, "feed owned by another ingest instance; retry")
			return fmt.Errorf("feed %s is owned by another instance", hf.FeedID)
		}
		st.accepted = true
		owned = append(owned, hf.FeedID)
		s.mu.Lock()
		s.owned[hf.FeedID] = ss
		s.mu.Unlock()
		s.cfg.Health.Connected(hf.FeedID)
	}
	metrics.SessionsTotal.WithLabelValues("accepted").Inc()
	ss.log.Info("edge session started", "fw_version", hello.FWVersion, "feeds", len(owned), "clock_offset_ms", hello.ClockOffsetMs, "encoding", ss.enc.String())

	if err := ss.send(ctx, proto.Welcome{ServerTimeMs: time.Now().UnixMilli(), Config: proto.WelcomeConfig{ADSBBatchIntervalMs: 1000}}); err != nil {
		return err
	}
	go ss.renewLoop(ctx, owned)
	go ss.ackLoop(ctx)

	for {
		f, err := ss.read(ctx)
		if err != nil {
			if c := context.Cause(ctx); c != nil && !errors.Is(c, context.Canceled) {
				return c
			}
			return err
		}
		if err := ss.handle(ctx, f); err != nil {
			return err
		}
	}
}

func (ss *session) renewLoop(ctx context.Context, feeds []string) {
	t := time.NewTicker(lease.Renew)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		for _, id := range feeds {
			ok, err := ss.s.cfg.Leases.Renew(ctx, id)
			if err == nil && !ok {
				ss.log.Error("lost the feed lease; ending the session", "feed_id", id)
				ss.fail(StatusFeedOwned, "feed lease lost", errors.New("lease lost"))
				return
			}
			if err != nil {
				ss.log.Warn("lease renewal failed", "feed_id", id, "err", err)
			}
		}
	}
}

func (ss *session) ackLoop(ctx context.Context) {
	t := time.NewTicker(ss.s.cfg.AckInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		var acks []proto.Ack
		ss.mu.Lock()
		for id, st := range ss.feeds {
			if st.hasDurable && (!st.hasAck || st.acked != st.durable) {
				acks = append(acks, proto.Ack{FeedID: id, ThroughSeq: st.durable})
				st.acked, st.hasAck = st.durable, true
			}
		}
		ss.mu.Unlock()
		for _, a := range acks {
			if err := ss.send(ctx, a); err != nil {
				return
			}
		}
	}
}

func (ss *session) feed(id string) *feedState {
	st := ss.feeds[id]
	if st == nil || !st.accepted {
		return nil
	}
	return st
}

func (ss *session) handle(ctx context.Context, f proto.Frame) error {
	s := ss.s
	switch m := f.(type) {
	case *proto.Hello:
		ss.closeWith(websocket.StatusPolicyViolation, "second hello")
		return errors.New("second hello")
	case *proto.CarrierOpen:
		st := ss.feed(m.FeedID)
		if st == nil {
			return nil
		}
		if st.open {
			ss.log.Warn("carrier_open while open; closing the previous carrier", "feed_id", m.FeedID)
			ss.closeCarrier(ctx, st, m.TsMs, "protocol")
		}
		st.open, st.carrier = true, nil
		st.traceID = m.TraceID
		if !traceRe.MatchString(st.traceID) {
			st.traceID = newTraceID()
		}
		s.cfg.Hub.Publish(m.FeedID, livestream.Record{Kind: livestream.Open, TsMs: m.TsMs, Payload: []byte(st.traceID)})
		s.cfg.Health.CarrierOpen(m.FeedID)
	case *proto.Audio:
		st := ss.feed(m.FeedID)
		if st == nil {
			return nil
		}
		if !st.open {
			ss.log.Warn("audio outside a carrier; dropped", "feed_id", m.FeedID, "seq", m.Seq)
			return nil
		}
		if len(m.Opus) == 0 || len(m.Opus) > livestream.MaxPayload {
			return nil
		}
		if st.seen && m.Seq != st.lastSeq+1 {
			if gap := m.Seq - st.lastSeq - 1; gap < 1<<31 {
				metrics.SeqGapFrames.WithLabelValues(m.FeedID).Add(float64(gap))
			}
		}
		st.seen, st.lastSeq = true, m.Seq
		st.carrier = append(st.carrier, backfill.Frame{Seq: m.Seq, StartMs: m.StartTsMs, Opus: m.Opus})
		s.cfg.Hub.Publish(m.FeedID, livestream.Record{Kind: livestream.Audio, Seq: m.Seq, TsMs: m.StartTsMs, Payload: m.Opus})
		s.cfg.Health.Packet(m.FeedID)
		if len(st.carrier) >= maxCarrierFrames {
			ss.submitCarrier(st) // a carrier that never closes is stored in 120 s pieces
		}
	case *proto.CarrierClose:
		st := ss.feed(m.FeedID)
		if st == nil || !st.open {
			return nil
		}
		ss.closeCarrier(ctx, st, m.TsMs, m.Reason)
		s.cfg.Health.CarrierClose(m.FeedID, m.Reason == proto.CloseForcedResquelch)
	case *proto.Health:
		if m.ClockOffsetMs != 0 || ss.offsetMs.Load() != 0 {
			ss.offsetMs.Store(m.ClockOffsetMs)
		}
		metrics.ClockOffset.WithLabelValues(ss.rc.ID).Set(float64(m.ClockOffsetMs))
		for _, hf := range m.Feeds {
			if ss.feed(hf.FeedID) == nil {
				continue
			}
			s.cfg.Health.Health(hf.FeedID, hf.SquelchDuty, hf.SNRDB)
			metrics.SquelchDuty.WithLabelValues(hf.FeedID).Set(hf.SquelchDuty)
			metrics.SNR.WithLabelValues(hf.FeedID).Set(hf.SNRDB)
		}
		if now := time.Now(); now.Sub(ss.lastSeen) > 30*time.Second {
			ss.lastSeen = now
			go func() {
				c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if err := s.cfg.Store.TouchReceiver(c, ss.rc.ID, now); err != nil {
					ss.log.Warn("receiver last_seen update failed", "err", err)
				}
			}()
		}
	case *proto.ADSB:
		ss.forwardADSB(m)
	case *proto.BackfillOffer:
		return ss.answerOffer(ctx, m)
	case *proto.BackfillDone:
		ss.backfillDone(ctx, m)
	}
	return nil
}

// closeCarrier publishes the close to the relay and stores the carrier.
func (ss *session) closeCarrier(_ context.Context, st *feedState, tsMs int64, reason string) {
	if reason == "" {
		reason = proto.CloseSquelch
	}
	ss.s.cfg.Hub.Publish(st.id, livestream.Record{Kind: livestream.Close, TsMs: tsMs, Payload: []byte(reason)})
	ss.submitCarrier(st)
	st.open = false
}

func (ss *session) submitCarrier(st *feedState) {
	frames := st.carrier
	st.carrier = nil
	if len(frames) == 0 {
		return
	}
	last := frames[len(frames)-1].Seq
	feedID := st.id
	err := ss.s.cfg.Writer.Submit(writer.Job{
		FeedID: feedID, TraceID: st.traceID, Source: writer.Live, ClockOffsetMs: ss.offsetMs.Load(), Frames: frames,
		Done: func(_ []store.Transmission, err error) {
			if err != nil {
				// Stop acknowledging and end the session: the edge reconnects and offers what
				// was not stored, which comes back as backfill.
				ss.fail(websocket.StatusInternalError, "storage failure; reconnect and backfill",
					fmt.Errorf("storing feed %s failed: %w", feedID, err))
				return
			}
			ss.mu.Lock()
			if fs := ss.feeds[feedID]; fs != nil {
				fs.durable, fs.hasDurable = last, true
			}
			ss.mu.Unlock()
		},
	})
	if err != nil {
		ss.log.Error("writer backlog; ending the session so the edge backfills", "feed_id", feedID, "err", err)
		ss.fail(websocket.StatusTryAgainLater, "ingest backlog; reconnect and backfill", err)
	}
}

func (ss *session) forwardADSB(m *proto.ADSB) {
	blocked := *ss.s.blocked.Load()
	off := ss.offsetMs.Load()
	for _, a := range m.Messages {
		icao := strings.ToLower(a.Icao24)
		switch {
		case !icaoRe.MatchString(icao):
			metrics.Positions.WithLabelValues("invalid").Inc()
			continue
		case blocked[icao]:
			// LADD and owner-blocked aircraft are dropped before anything stores them.
			metrics.Positions.WithLabelValues("blocked").Inc()
			continue
		}
		msg, err := bus.JSON(bus.TopicPositionsRaw, icao, "", positionRaw{
			SchemaVersion: 1, Icao24: icao, Ts: time.UnixMilli(a.TsMs - off).UTC().Format(writer.TimeFormat),
			Lat: a.Lat, Lon: a.Lon, AltFt: a.AltFt, GsKt: a.GsKt, TrackDeg: a.TrackDeg, VrateFpm: a.VrateFpm,
			Squawk: a.Squawk, Callsign: trimPtr(a.Callsign), OnGround: a.OnGround, Source: "own",
		})
		if err == nil && ss.s.cfg.Bus.Publish(msg) {
			metrics.Positions.WithLabelValues("published").Inc()
		}
	}
}

type positionRaw struct {
	SchemaVersion int      `json:"schema_version"`
	Icao24        string   `json:"icao24"`
	Ts            string   `json:"ts"`
	Lat           float64  `json:"lat"`
	Lon           float64  `json:"lon"`
	AltFt         *int     `json:"alt_ft"`
	GsKt          *float64 `json:"gs_kt"`
	TrackDeg      *float64 `json:"track_deg"`
	VrateFpm      *int     `json:"vrate_fpm"`
	Squawk        *string  `json:"squawk"`
	Callsign      *string  `json:"callsign"`
	OnGround      bool     `json:"on_ground"`
	Source        string   `json:"source"`
}

func trimPtr(s *string) *string {
	if s == nil {
		return nil
	}
	t := strings.TrimSpace(*s)
	if t == "" {
		return nil
	}
	return &t
}

// answerOffer requests exactly the missing sub-ranges of each offered range. It runs inline in
// the read loop, so every request goes out before any audio sent after the offer is read (and
// therefore before it can be acknowledged), as the contract requires.
func (ss *session) answerOffer(ctx context.Context, m *proto.BackfillOffer) error {
	s := ss.s
	flushed := map[string]bool{}
	for _, rg := range m.Ranges {
		if ss.feed(rg.FeedID) == nil || rg.ToMs <= rg.FromMs {
			continue
		}
		if !flushed[rg.FeedID] {
			// Audio from an earlier session may still be in the writer queue.
			fctx, cancel := context.WithTimeout(ctx, 60*time.Second)
			err := s.cfg.Writer.Flush(fctx, rg.FeedID)
			cancel()
			if err != nil {
				return fmt.Errorf("flush before backfill: %w", err)
			}
			flushed[rg.FeedID] = true
		}
		have, err := s.cfg.Store.Coverage(ctx, rg.FeedID, rg.FromMs, rg.ToMs)
		if err != nil {
			ss.closeWith(websocket.StatusTryAgainLater, "database unavailable")
			return err
		}
		var set backfill.Set
		for _, h := range have {
			set.Add(h)
		}
		for _, miss := range set.Missing(backfill.Range{From: rg.FromMs, To: rg.ToMs}) {
			for from := miss.From; from < miss.To; from += maxBackfillChunk {
				to := min(miss.To, from+maxBackfillChunk)
				if err := ss.request(ctx, rg.FeedID, from, to); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (ss *session) request(ctx context.Context, feedID string, from, to int64) error {
	s := ss.s
	id := newUploadID()
	u := Upload{ID: id, ReceiverID: ss.rc.ID, FeedID: feedID, FromMs: from, ToMs: to, ClockOffsetMs: ss.offsetMs.Load()}
	if err := s.cfg.Uploads.Put(ctx, u); err != nil {
		ss.closeWith(websocket.StatusTryAgainLater, "upload registry unavailable")
		return err
	}
	exp := time.Now().Add(UploadTTL).Unix()
	put := fmt.Sprintf("%s/v1/edge/upload/%s?exp=%d&sig=%s", s.cfg.PublicURL, id, exp, uploadSig(s.cfg.UploadSecret, id, exp))
	metrics.BackfillReqs.Inc()
	ss.log.Info("backfill requested", "feed_id", feedID, "upload_id", id, "from_ms", from, "to_ms", to)
	return ss.send(ctx, proto.BackfillRequest{UploadID: id, FeedID: feedID, FromMs: from, ToMs: to, PutURL: put})
}

func (ss *session) backfillDone(ctx context.Context, m *proto.BackfillDone) {
	u, ok, err := ss.s.cfg.Uploads.Get(ctx, m.UploadID)
	log := ss.log.With("upload_id", m.UploadID, "feed_id", m.FeedID)
	switch {
	case err != nil:
		log.Error("backfill_done: registry error", "err", err)
	case !ok || u.ReceiverID != ss.rc.ID || u.FeedID != m.FeedID || u.FromMs != m.FromMs || u.ToMs != m.ToMs:
		metrics.BackfillUploads.WithLabelValues("mismatch").Inc()
		log.Error("backfill_done does not match a request")
	case m.Bytes == 0 && strings.EqualFold(m.SHA256, emptySHA):
		metrics.BackfillUploads.WithLabelValues("empty").Inc()
		log.Info("backfill range empty at the edge")
	case !u.Uploaded || u.Bytes != m.Bytes || !strings.EqualFold(u.SHA256, m.SHA256):
		metrics.BackfillUploads.WithLabelValues("mismatch").Inc()
		log.Error("backfill_done does not match the upload", "uploaded", u.Uploaded, "bytes", u.Bytes, "done_bytes", m.Bytes)
	default:
		metrics.BackfillUploads.WithLabelValues("ok").Inc()
		log.Info("backfill done", "frames", u.Frames, "bytes", u.Bytes)
	}
}

func (ss *session) cleanup() {
	s := ss.s
	now := time.Now().UnixMilli()
	var feeds []string
	for id, st := range ss.feeds {
		if !st.accepted {
			continue
		}
		feeds = append(feeds, id)
		if st.open {
			s.cfg.Hub.End(id, now)
			ss.submitCarrier(st) // partial carrier: stored as live (it was relayed live)
			st.open = false
		}
	}
	// Store everything before giving the feeds up, so the next owner's coverage is complete.
	for _, id := range feeds {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		if err := s.cfg.Writer.Flush(ctx, id); err != nil {
			ss.log.Error("flush on session end failed", "feed_id", id, "err", err)
		}
		cancel()
	}
	s.mu.Lock()
	for _, id := range feeds {
		if s.owned[id] == ss {
			delete(s.owned, id)
		}
	}
	if s.sessions[ss.rc.ID] == ss {
		delete(s.sessions, ss.rc.ID)
	}
	s.mu.Unlock()
	for _, id := range feeds {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := s.cfg.Leases.Release(ctx, id); err != nil {
			ss.log.Warn("lease release failed (it expires on its own)", "feed_id", id, "err", err)
		}
		cancel()
		s.cfg.Health.Disconnected(id)
	}
	close(ss.done)
}

// ---- backfill upload

func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	exp, _ := strconv.ParseInt(r.URL.Query().Get("exp"), 10, 64)
	if !hmac.Equal([]byte(r.URL.Query().Get("sig")), []byte(uploadSig(s.cfg.UploadSecret, id, exp))) {
		http.Error(w, "bad signature", http.StatusForbidden)
		return
	}
	if time.Now().Unix() > exp {
		http.Error(w, "upload URL expired", http.StatusForbidden)
		return
	}
	rc, code, err := s.receiver(r)
	if err != nil {
		http.Error(w, err.Error(), code)
		return
	}
	u, ok, err := s.cfg.Uploads.Get(r.Context(), id)
	if err != nil {
		http.Error(w, "registry unavailable", http.StatusServiceUnavailable)
		return
	}
	if !ok || u.ReceiverID != rc.ID {
		http.Error(w, "unknown upload", http.StatusNotFound)
		return
	}
	log := s.log.With("receiver_id", rc.ID, "upload_id", id, "feed_id", u.FeedID)
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxUploadBytes))
	if err != nil {
		http.Error(w, "body too large or unreadable", http.StatusRequestEntityTooLarge)
		return
	}
	feedID, runs, err := backfill.Parse(body)
	if err == nil && feedID != u.FeedID {
		err = fmt.Errorf("file is feed %s, request was %s", feedID, u.FeedID)
	}
	rg := backfill.Range{From: u.FromMs, To: u.ToMs}
	frames := 0
	for _, run := range runs {
		for _, f := range run.Frames() {
			if err == nil && !rg.Contains(f.StartMs) {
				err = fmt.Errorf("frame seq %d at %d is outside [%d, %d)", f.Seq, f.StartMs, u.FromMs, u.ToMs)
			}
		}
		frames += len(run.Packets)
	}
	if err != nil {
		metrics.BackfillUploads.WithLabelValues("rejected").Inc()
		log.Warn("backfill upload rejected", "err", err)
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	// Store every run (never relayed: backfill does not enter the hub) and answer once durable.
	results := make(chan error, len(runs))
	for _, run := range runs {
		if err := s.cfg.Writer.Submit(writer.Job{FeedID: u.FeedID, Source: writer.Backfill, ClockOffsetMs: u.ClockOffsetMs,
			Frames: run.Frames(), Done: func(_ []store.Transmission, err error) { results <- err }}); err != nil {
			http.Error(w, "ingest busy; retry", http.StatusServiceUnavailable)
			return
		}
	}
	for range runs {
		select {
		case err := <-results:
			if err != nil {
				metrics.BackfillUploads.WithLabelValues("failed").Inc()
				log.Error("backfill store failed", "err", err)
				http.Error(w, "storage failure; retry", http.StatusServiceUnavailable)
				return
			}
		case <-r.Context().Done():
			return
		}
	}
	sum := sha256.Sum256(body)
	u.Uploaded, u.Bytes, u.SHA256, u.Frames = true, int64(len(body)), hex.EncodeToString(sum[:]), frames
	if err := s.cfg.Uploads.Put(r.Context(), u); err != nil {
		http.Error(w, "registry unavailable", http.StatusServiceUnavailable)
		return
	}
	log.Info("backfill uploaded", "frames", frames, "runs", len(runs), "bytes", len(body))
	w.WriteHeader(http.StatusOK)
}

// ---- helpers

func abs(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// newTraceID mints a 128-bit trace id for a carrier whose edge sent none or a malformed one.
func newTraceID() string { return randomHex(16) }

// newUploadID is an unguessable backfill upload id (the signature is the authorization).
func newUploadID() string { return randomHex(16) }
