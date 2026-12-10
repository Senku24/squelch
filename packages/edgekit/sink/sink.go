// Package sink is a reference implementation of the cloud side of the edge protocol
// (contracts/edge-protocol.md). It accepts mTLS WebSocket connections from receivers, checks
// every protocol rule, answers welcome/ack/backfill_request, accepts backfill uploads and keeps a
// Report. It stores no audio beyond the report and is for tests and local development only;
// services/ingest is the production implementation.
package sink

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/squelch/squelch/packages/edgekit/backfill"
	"github.com/squelch/squelch/packages/edgekit/devpki"
	"github.com/squelch/squelch/packages/edgekit/proto"
)

// Config configures a sink.
type Config struct {
	Addr string      // listen address, default 127.0.0.1:0
	TLS  *tls.Config // default devpki.ServerTLS()
	// AllowedFingerprints maps cert fingerprint -> receiver id. Nil accepts any cert from the CA.
	AllowedFingerprints map[string]string
	AckInterval         time.Duration // default 2 s (contract)
	ADSBBatchIntervalMs int           // sent in welcome, default 1000
	// SkipBackfill disables answering backfill_offer with backfill_request.
	SkipBackfill bool
	Logf         func(format string, args ...any)
}

// Transmission is one carrier_open/carrier_close pair.
type Transmission struct {
	OpenMs  int64  `json:"open_ms"`
	CloseMs int64  `json:"close_ms"`
	Frames  int    `json:"frames"`
	Reason  string `json:"reason,omitempty"`
}

// SeqRun is a run of consecutive frames (seq and 20 ms steps).
type SeqRun struct {
	FirstSeq uint32 `json:"first_seq"`
	StartMs  int64  `json:"start_ms"`
	Frames   int    `json:"frames"`
}

func (r *SeqRun) next(seq uint32, startMs int64) bool {
	return seq == r.FirstSeq+uint32(r.Frames) && startMs == r.StartMs+int64(r.Frames)*backfill.FrameMs
}

func appendRun(runs []SeqRun, seq uint32, startMs int64) []SeqRun {
	if n := len(runs); n > 0 && runs[n-1].next(seq, startMs) {
		runs[n-1].Frames++
		return runs
	}
	return append(runs, SeqRun{FirstSeq: seq, StartMs: startMs, Frames: 1})
}

// FeedStats summarises one feed within a session.
type FeedStats struct {
	AudioFrames     int            `json:"audio_frames"`
	FirstSeq        uint32         `json:"first_seq"`
	LastSeq         uint32         `json:"last_seq"`
	SeqGapFrames    int            `json:"seq_gap_frames"`
	Transmissions   []Transmission `json:"transmissions"`
	ForcedResquelch int            `json:"forced_resquelch"`
	StuckReported   bool           `json:"stuck_reported"`
	MaxSquelchDuty  float64        `json:"max_squelch_duty"`
	Runs            []SeqRun       `json:"runs"` // live audio frames
	TraceIDs        int            `json:"trace_ids"`
	open            *Transmission
	seen            bool
	lastStartTs     int64
}

// Aircraft summarises ADS-B for one icao24.
type Aircraft struct {
	Callsign string   `json:"callsign,omitempty"`
	Messages int      `json:"messages"`
	Squawks  []string `json:"squawks,omitempty"`
	MaxAltFt int      `json:"max_alt_ft"`
	MinAltFt int      `json:"min_alt_ft"`
}

// Backfill is one requested upload.
type Backfill struct {
	UploadID string   `json:"upload_id"`
	FeedID   string   `json:"feed_id"`
	FromMs   int64    `json:"from_ms"`
	ToMs     int64    `json:"to_ms"`
	Uploaded bool     `json:"uploaded"`
	Bytes    int64    `json:"bytes"`
	Packets  int      `json:"packets"`
	Runs     []SeqRun `json:"runs,omitempty"`
	Empty    bool     `json:"empty,omitempty"` // edge had no frames in the range
	Done     bool     `json:"done"`
	Verified bool     `json:"verified"` // done frame matched the uploaded bytes and the file parsed
	Error    string   `json:"error,omitempty"`
	session  int
	sha256   string
}

// Session is one receiver connection.
type Session struct {
	ID           int                   `json:"id"`
	ReceiverID   string                `json:"receiver_id"`
	FWVersion    string                `json:"fw_version"`
	Fingerprint  string                `json:"fingerprint"`
	Encoding     string                `json:"encoding"`
	Connected    time.Time             `json:"connected"`
	Disconnected *time.Time            `json:"disconnected,omitempty"`
	Frames       map[string]int        `json:"frames"`
	Feeds        map[string]*FeedStats `json:"feeds"`
	Aircraft     map[string]*Aircraft  `json:"aircraft"`
	Offers       []proto.BackfillRange `json:"offers,omitempty"`
	Violations   []string              `json:"violations,omitempty"`
	declared     map[string]bool
	conn         *websocket.Conn
	enc          proto.Encoding
	wmu          sync.Mutex
	acked        map[string]uint32
}

// Report is everything the sink has seen.
type Report struct {
	Sessions  []*Session  `json:"sessions"`
	Backfills []*Backfill `json:"backfills"`
}

// Server is a running sink.
type Server struct {
	cfg       Config
	ln        net.Listener
	http      *http.Server
	secret    []byte
	mu        sync.Mutex
	report    Report
	nextID    int
	live      map[string]*Session // receiver id -> current session
	backfills map[string]*Backfill
	// held is what the cloud has per feed (live frames and verified backfill); requested is what
	// it has asked for and not yet received.
	held      map[string]*backfill.Set
	requested map[string]*backfill.Set
	wg        sync.WaitGroup
}

func setOf(m map[string]*backfill.Set, id string) *backfill.Set {
	if m[id] == nil {
		m[id] = &backfill.Set{}
	}
	return m[id]
}

var (
	icaoRe  = regexp.MustCompile(`^[0-9a-f]{6}$`)
	traceRe = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

var emptySHA = func() string { h := sha256.Sum256(nil); return hex.EncodeToString(h[:]) }()

type logfWriter func(string, ...any)

func (w logfWriter) Write(b []byte) (int, error) {
	w("%s", strings.TrimRight(string(b), "\n"))
	return len(b), nil
}

// Start listens and serves until Close.
func Start(cfg Config) (*Server, error) {
	if cfg.Addr == "" {
		cfg.Addr = "127.0.0.1:0"
	}
	if cfg.TLS == nil {
		cfg.TLS = devpki.ServerTLS()
	}
	if cfg.AckInterval == 0 {
		cfg.AckInterval = 2 * time.Second
	}
	if cfg.ADSBBatchIntervalMs == 0 {
		cfg.ADSBBatchIntervalMs = 1000
	}
	if cfg.Logf == nil {
		cfg.Logf = func(string, ...any) {}
	}
	ln, err := tls.Listen("tcp", cfg.Addr, cfg.TLS)
	if err != nil {
		return nil, err
	}
	s := &Server{cfg: cfg, ln: ln, live: map[string]*Session{}, backfills: map[string]*Backfill{},
		held: map[string]*backfill.Set{}, requested: map[string]*backfill.Set{}}
	s.secret = make([]byte, 32)
	if _, err := rand.Read(s.secret); err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/edge", s.handleEdge)
	mux.HandleFunc("PUT /upload/{id}", s.handleUpload)
	mux.HandleFunc("GET /report", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(s.Report())
	})
	mux.HandleFunc("POST /command", s.handleCommand)
	// Route net/http's own errors (TLS handshakes cut by fault injection) through Logf.
	s.http = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second, ErrorLog: log.New(logfWriter(cfg.Logf), "", 0)}
	go func() { _ = s.http.Serve(ln) }()
	return s, nil
}

// Addr is the listening address.
func (s *Server) Addr() string { return s.ln.Addr().String() }

// URL is the edge WebSocket endpoint.
func (s *Server) URL() string { return "wss://" + s.Addr() + "/v1/edge" }

// Close stops the server and waits for sessions to end.
func (s *Server) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s.mu.Lock()
	for _, sess := range s.live {
		sess.conn.CloseNow()
	}
	s.mu.Unlock()
	err := s.http.Shutdown(ctx)
	s.wg.Wait()
	return err
}

// Report returns a deep copy of the current report.
func (s *Server) Report() Report {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, _ := json.Marshal(s.report)
	var r Report
	_ = json.Unmarshal(b, &r)
	return r
}

// SendCommand sends a command frame to the receiver's live session.
func (s *Server) SendCommand(receiverID string, c proto.Command) error {
	s.mu.Lock()
	sess := s.live[receiverID]
	s.mu.Unlock()
	if sess == nil {
		return fmt.Errorf("receiver %s not connected", receiverID)
	}
	return s.send(context.Background(), sess, c)
}

func (s *Server) handleCommand(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if err := s.SendCommand(q.Get("receiver"), proto.Command{Name: q.Get("name"), FeedID: q.Get("feed")}); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) violation(sess *Session, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	if len(sess.Violations) < 200 {
		sess.Violations = append(sess.Violations, msg)
	}
	s.cfg.Logf("sink: session %d (%s): violation: %s", sess.ID, sess.ReceiverID, msg)
}

func (s *Server) send(ctx context.Context, sess *Session, f proto.Frame) error {
	data, text, err := proto.Encode(f, sess.enc)
	if err != nil {
		return err
	}
	typ := websocket.MessageBinary
	if text {
		typ = websocket.MessageText
	}
	sess.wmu.Lock()
	defer sess.wmu.Unlock()
	wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return sess.conn.Write(wctx, typ, data)
}

func (s *Server) handleEdge(w http.ResponseWriter, r *http.Request) {
	if r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
		http.Error(w, "client certificate required", http.StatusUnauthorized)
		return
	}
	fp := devpki.Fingerprint(r.TLS.PeerCertificates[0].Raw)
	allowedID := ""
	if s.cfg.AllowedFingerprints != nil {
		id, ok := s.cfg.AllowedFingerprints[fp]
		if !ok {
			http.Error(w, "unknown receiver", http.StatusForbidden)
			return
		}
		allowedID = id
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

	s.mu.Lock()
	s.nextID++
	sess := &Session{
		ID: s.nextID, Fingerprint: fp, Encoding: enc.String(), Connected: time.Now(),
		Frames: map[string]int{}, Feeds: map[string]*FeedStats{}, Aircraft: map[string]*Aircraft{},
		declared: map[string]bool{}, conn: conn, enc: enc, acked: map[string]uint32{},
	}
	s.report.Sessions = append(s.report.Sessions, sess)
	s.mu.Unlock()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	err = s.serve(ctx, sess, allowedID, r.Host)

	s.mu.Lock()
	now := time.Now()
	sess.Disconnected = &now
	if s.live[sess.ReceiverID] == sess {
		delete(s.live, sess.ReceiverID)
	}
	s.mu.Unlock()
	if err != nil {
		s.cfg.Logf("sink: session %d ended: %v", sess.ID, err)
	}
	conn.CloseNow()
}

func (s *Server) serve(ctx context.Context, sess *Session, allowedID, host string) error {
	// First frame must be hello, within 10 s.
	hctx, hcancel := context.WithTimeout(ctx, 10*time.Second)
	f, err := s.read(hctx, sess)
	hcancel()
	if err != nil {
		return err
	}
	hello, ok := f.(*proto.Hello)
	s.mu.Lock()
	if !ok {
		s.violation(sess, "first frame is %s, want hello", f.FrameType().Name())
		s.mu.Unlock()
		_ = sess.conn.Close(websocket.StatusPolicyViolation, "hello first")
		return errors.New("no hello")
	}
	sess.Frames["hello"]++
	sess.ReceiverID, sess.FWVersion = hello.ReceiverID, hello.FWVersion
	if allowedID != "" && allowedID != hello.ReceiverID {
		s.violation(sess, "hello receiver_id %s does not match certificate (%s)", hello.ReceiverID, allowedID)
	}
	if len(hello.Feeds) == 0 {
		s.violation(sess, "hello lists no feeds")
	}
	for _, hf := range hello.Feeds {
		sess.declared[hf.FeedID] = true
	}
	if prev := s.live[hello.ReceiverID]; prev != nil {
		prev.conn.CloseNow() // one connection per receiver: newest wins
	}
	s.live[hello.ReceiverID] = sess
	s.mu.Unlock()

	if err := s.send(ctx, sess, proto.Welcome{ServerTimeMs: time.Now().UnixMilli(), Config: proto.WelcomeConfig{ADSBBatchIntervalMs: s.cfg.ADSBBatchIntervalMs}}); err != nil {
		return err
	}

	go s.ackLoop(ctx, sess)

	for {
		f, err := s.read(ctx, sess)
		if err != nil {
			return err
		}
		s.handleFrame(ctx, sess, f, host)
	}
}

func (s *Server) read(ctx context.Context, sess *Session) (proto.Frame, error) {
	typ, data, err := sess.conn.Read(ctx)
	if err != nil {
		return nil, err
	}
	if (typ == websocket.MessageText) != (sess.enc == proto.JSON) {
		s.mu.Lock()
		s.violation(sess, "message type %v does not match negotiated encoding %s", typ, sess.enc)
		s.mu.Unlock()
	}
	f, err := proto.Decode(data, typ == websocket.MessageText)
	if err != nil {
		s.mu.Lock()
		s.violation(sess, "undecodable frame: %v", err)
		s.mu.Unlock()
		return nil, err
	}
	return f, nil
}

func (s *Server) ackLoop(ctx context.Context, sess *Session) {
	t := time.NewTicker(s.cfg.AckInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		var acks []proto.Ack
		s.mu.Lock()
		for id, fs := range sess.Feeds {
			if prev, ok := sess.acked[id]; fs.seen && (!ok || prev != fs.LastSeq) {
				acks = append(acks, proto.Ack{FeedID: id, ThroughSeq: fs.LastSeq})
				sess.acked[id] = fs.LastSeq
			}
		}
		s.mu.Unlock()
		sort.Slice(acks, func(i, j int) bool { return acks[i].FeedID < acks[j].FeedID })
		for _, a := range acks {
			if err := s.send(ctx, sess, a); err != nil {
				return
			}
		}
	}
}

func (s *Server) feed(sess *Session, id string) *FeedStats {
	if !sess.declared[id] {
		s.violation(sess, "feed %s not declared in hello", id)
	}
	fs := sess.Feeds[id]
	if fs == nil {
		fs = &FeedStats{Transmissions: []Transmission{}}
		sess.Feeds[id] = fs
	}
	return fs
}

func (s *Server) handleFrame(ctx context.Context, sess *Session, f proto.Frame, host string) {
	var requests []proto.BackfillRequest
	s.mu.Lock()
	name := f.FrameType().Name()
	sess.Frames[name]++
	if !f.FrameType().FromEdge() {
		s.violation(sess, "edge sent cloud frame %s", name)
	}
	switch m := f.(type) {
	case *proto.Hello:
		s.violation(sess, "second hello on one connection")
	case *proto.CarrierOpen:
		fs := s.feed(sess, m.FeedID)
		if fs.open != nil {
			s.violation(sess, "carrier_open on %s while already open", m.FeedID)
		}
		fs.open = &Transmission{OpenMs: m.TsMs}
		if m.TraceID != "" {
			if !traceRe.MatchString(m.TraceID) {
				s.violation(sess, "bad trace_id %q on %s", m.TraceID, m.FeedID)
			}
			fs.TraceIDs++
		}
	case *proto.Audio:
		fs := s.feed(sess, m.FeedID)
		if fs.open == nil {
			s.violation(sess, "audio on %s outside a carrier", m.FeedID)
		} else {
			fs.open.Frames++
		}
		if len(m.Opus) == 0 {
			s.violation(sess, "empty opus payload on %s seq %d", m.FeedID, m.Seq)
		}
		if fs.seen {
			want := fs.LastSeq + 1 // uint32 wraps per contract
			if gap := m.Seq - want; gap != 0 {
				if gap > 1<<31 {
					s.violation(sess, "seq went backwards on %s: %d after %d", m.FeedID, m.Seq, fs.LastSeq)
				} else {
					fs.SeqGapFrames += int(gap)
				}
			}
			if m.StartTsMs < fs.lastStartTs {
				s.violation(sess, "audio start_ts_ms went backwards on %s", m.FeedID)
			}
		} else {
			fs.FirstSeq = m.Seq
			fs.seen = true
		}
		fs.LastSeq = m.Seq
		fs.lastStartTs = m.StartTsMs
		fs.AudioFrames++
		fs.Runs = appendRun(fs.Runs, m.Seq, m.StartTsMs)
		setOf(s.held, m.FeedID).Add(backfill.Range{From: m.StartTsMs, To: m.StartTsMs + backfill.FrameMs})
	case *proto.CarrierClose:
		fs := s.feed(sess, m.FeedID)
		if fs.open == nil {
			s.violation(sess, "carrier_close on %s without carrier_open", m.FeedID)
			break
		}
		if m.TsMs < fs.open.OpenMs {
			s.violation(sess, "carrier_close before carrier_open on %s", m.FeedID)
		}
		fs.open.CloseMs, fs.open.Reason = m.TsMs, m.Reason
		fs.Transmissions = append(fs.Transmissions, *fs.open)
		fs.open = nil
		if m.Reason == proto.CloseForcedResquelch {
			fs.ForcedResquelch++
		}
	case *proto.Health:
		for _, hf := range m.Feeds {
			fs := s.feed(sess, hf.FeedID)
			if hf.SquelchDuty < 0 || hf.SquelchDuty > 1 {
				s.violation(sess, "squelch_duty %v out of range on %s", hf.SquelchDuty, hf.FeedID)
			}
			if hf.SquelchDuty > fs.MaxSquelchDuty {
				fs.MaxSquelchDuty = hf.SquelchDuty
			}
			if hf.StuckSquelch {
				fs.StuckReported = true
			}
		}
	case *proto.ADSB:
		if len(m.Messages) > proto.MaxADSBPerFrame {
			s.violation(sess, "adsb batch of %d exceeds %d", len(m.Messages), proto.MaxADSBPerFrame)
		}
		for _, a := range m.Messages {
			if !icaoRe.MatchString(a.Icao24) {
				s.violation(sess, "bad icao24 %q", a.Icao24)
				continue
			}
			ac := sess.Aircraft[a.Icao24]
			if ac == nil {
				ac = &Aircraft{MinAltFt: 1 << 30}
				sess.Aircraft[a.Icao24] = ac
			}
			ac.Messages++
			if a.Callsign != nil {
				ac.Callsign = *a.Callsign
			}
			if a.Squawk != nil && !contains(ac.Squawks, *a.Squawk) {
				ac.Squawks = append(ac.Squawks, *a.Squawk)
			}
			if a.AltFt != nil {
				ac.MaxAltFt = max(ac.MaxAltFt, *a.AltFt)
				ac.MinAltFt = min(ac.MinAltFt, *a.AltFt)
			}
		}
	case *proto.BackfillOffer:
		for _, rg := range m.Ranges {
			s.feed(sess, rg.FeedID)
			if rg.ToMs < rg.FromMs {
				s.violation(sess, "backfill range to < from on %s", rg.FeedID)
				continue
			}
			sess.Offers = append(sess.Offers, rg)
			if s.cfg.SkipBackfill {
				continue
			}
			// Request only what is neither held nor already requested.
			var have backfill.Set
			for _, r := range setOf(s.held, rg.FeedID).Ranges() {
				have.Add(r)
			}
			for _, r := range setOf(s.requested, rg.FeedID).Ranges() {
				have.Add(r)
			}
			for _, miss := range have.Missing(backfill.Range{From: rg.FromMs, To: rg.ToMs}) {
				id := newID()
				b := &Backfill{UploadID: id, FeedID: rg.FeedID, FromMs: miss.From, ToMs: miss.To, session: sess.ID}
				s.backfills[id] = b
				s.report.Backfills = append(s.report.Backfills, b)
				setOf(s.requested, rg.FeedID).Add(miss)
				requests = append(requests, proto.BackfillRequest{UploadID: id, FeedID: rg.FeedID, FromMs: miss.From, ToMs: miss.To, PutURL: s.putURL(host, id)})
			}
		}
	case *proto.BackfillDone:
		b := s.backfills[m.UploadID]
		switch {
		case b == nil:
			s.violation(sess, "backfill_done for unknown upload %s", m.UploadID)
		case b.Done:
			s.violation(sess, "second backfill_done for %s", m.UploadID)
		case !b.Uploaded && m.Bytes == 0:
			// Nothing in the range at the edge: no upload, SHA-256 of empty input.
			b.Done, b.Empty = true, true
			b.Verified = strings.EqualFold(m.SHA256, emptySHA) && m.FeedID == b.FeedID && m.FromMs == b.FromMs && m.ToMs == b.ToMs
			if !b.Verified {
				s.violation(sess, "empty backfill_done %s does not match the request", m.UploadID)
			}
		case !b.Uploaded:
			s.violation(sess, "backfill_done for %s before upload", m.UploadID)
		default:
			b.Done = true
			b.Verified = b.Error == "" && m.Bytes == b.Bytes && strings.EqualFold(m.SHA256, b.sha256) &&
				m.FeedID == b.FeedID && m.FromMs == b.FromMs && m.ToMs == b.ToMs
			if !b.Verified {
				s.violation(sess, "backfill_done %s does not match the upload: %s", m.UploadID, b.Error)
			}
		}
		if b != nil && b.Verified {
			rg := backfill.Range{From: b.FromMs, To: b.ToMs}
			setOf(s.requested, b.FeedID).Remove(rg)
			for _, r := range b.Runs {
				setOf(s.held, b.FeedID).Add(backfill.Range{From: r.StartMs, To: r.StartMs + int64(r.Frames)*backfill.FrameMs})
			}
		}
	}
	s.mu.Unlock()
	for _, rq := range requests {
		_ = s.send(ctx, sess, rq)
	}
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Server) sign(id string) string {
	m := hmac.New(sha256.New, s.secret)
	m.Write([]byte(id))
	return hex.EncodeToString(m.Sum(nil))
}

func (s *Server) putURL(host, id string) string {
	if host == "" {
		host = s.Addr()
	}
	return fmt.Sprintf("https://%s/upload/%s?sig=%s", host, id, s.sign(id))
}

func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !hmac.Equal([]byte(r.URL.Query().Get("sig")), []byte(s.sign(id))) {
		http.Error(w, "bad signature", http.StatusForbidden)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 512<<20))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.backfills[id]
	if b == nil {
		http.Error(w, "unknown upload", http.StatusNotFound)
		return
	}
	sum := sha256.Sum256(body)
	b.Uploaded, b.Bytes, b.sha256, b.Error, b.Runs, b.Packets = true, int64(len(body)), hex.EncodeToString(sum[:]), "", nil, 0
	feedID, runs, err := backfill.Parse(body)
	switch {
	case err != nil:
		b.Error = err.Error()
	case feedID != b.FeedID:
		b.Error = fmt.Sprintf("file is feed %s, request was %s", feedID, b.FeedID)
	default:
		rg := backfill.Range{From: b.FromMs, To: b.ToMs}
		for _, r := range runs {
			for _, f := range r.Frames() {
				if !rg.Contains(f.StartMs) {
					b.Error = fmt.Sprintf("frame seq %d at %d is outside [%d, %d)", f.Seq, f.StartMs, b.FromMs, b.ToMs)
				}
				b.Runs = appendRun(b.Runs, f.Seq, f.StartMs)
			}
			b.Packets += len(r.Packets)
		}
	}
	w.WriteHeader(http.StatusOK)
}

// ---- report helpers

// Feed aggregates one feed across all sessions.
func (r Report) Feed(feedID string) FeedStats {
	var out FeedStats
	for _, s := range r.Sessions {
		fs := s.Feeds[feedID]
		if fs == nil {
			continue
		}
		out.AudioFrames += fs.AudioFrames
		out.SeqGapFrames += fs.SeqGapFrames
		out.Transmissions = append(out.Transmissions, fs.Transmissions...)
		out.ForcedResquelch += fs.ForcedResquelch
		out.StuckReported = out.StuckReported || fs.StuckReported
		out.MaxSquelchDuty = max(out.MaxSquelchDuty, fs.MaxSquelchDuty)
		out.Runs = append(out.Runs, fs.Runs...)
		out.TraceIDs += fs.TraceIDs
	}
	return out
}

// FeedFrames returns seq -> start time of every frame of a feed the cloud received, live and by
// verified backfill. A frame received both ways is reported in both maps.
func (r Report) FeedFrames(feedID string) (live, backfilled map[uint32]int64) {
	live, backfilled = map[uint32]int64{}, map[uint32]int64{}
	expand := func(m map[uint32]int64, runs []SeqRun) {
		for _, run := range runs {
			for i := 0; i < run.Frames; i++ {
				m[run.FirstSeq+uint32(i)] = run.StartMs + int64(i)*backfill.FrameMs
			}
		}
	}
	for _, s := range r.Sessions {
		if fs := s.Feeds[feedID]; fs != nil {
			expand(live, fs.Runs)
		}
	}
	for _, b := range r.Backfills {
		if b.FeedID == feedID && b.Verified {
			expand(backfilled, b.Runs)
		}
	}
	return live, backfilled
}

// Violations lists every protocol violation across sessions.
func (r Report) Violations() []string {
	var out []string
	for _, s := range r.Sessions {
		for _, v := range s.Violations {
			out = append(out, fmt.Sprintf("session %d: %s", s.ID, v))
		}
	}
	return out
}

// Aircraft merges ADS-B summaries across sessions.
func (r Report) Aircraft() map[string]Aircraft {
	out := map[string]Aircraft{}
	for _, s := range r.Sessions {
		for id, a := range s.Aircraft {
			cur, ok := out[id]
			if !ok {
				cur = Aircraft{MinAltFt: a.MinAltFt}
			}
			cur.Messages += a.Messages
			if a.Callsign != "" {
				cur.Callsign = a.Callsign
			}
			for _, sq := range a.Squawks {
				if !contains(cur.Squawks, sq) {
					cur.Squawks = append(cur.Squawks, sq)
				}
			}
			cur.MaxAltFt = max(cur.MaxAltFt, a.MaxAltFt)
			cur.MinAltFt = min(cur.MinAltFt, a.MinAltFt)
			out[id] = cur
		}
	}
	return out
}
