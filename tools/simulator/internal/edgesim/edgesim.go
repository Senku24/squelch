// Package edgesim plays a compiled scenario over the edge protocol, behaving like the edge daemon:
// mTLS WebSocket, hello/welcome, live frames, a ring buffer, reconnect after a drop with a
// backfill offer, backfill uploads to presigned URLs, and resquelch commands.
package edgesim

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/url"
	"sort"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/squelch/squelch/packages/edgekit/backfill"
	"github.com/squelch/squelch/packages/edgekit/devpki"
	"github.com/squelch/squelch/packages/edgekit/proto"
	"github.com/squelch/squelch/tools/simulator/internal/scenario"
	"github.com/squelch/squelch/tools/simulator/internal/timeline"
)

// Options configure a run.
type Options struct {
	URL       string         // wss://host:port/v1/edge
	Encoding  proto.Encoding // CBOR (default) or JSON
	Speed     float64        // 1 = real time; >1 compresses wall time (timestamps follow scenario time)
	Loops     int            // 1 = once (default); <0 = forever
	FWVersion string
	TLS       *tls.Config // default devpki.ClientTLS(scenario receiver)
	Truth     io.Writer   // optional: one JSON line of ground truth per transmission
	Beeps     *Beeps      // optional: latency-harness beeps (WP5)
	Logf      func(format string, args ...any)
}

// Stats is what the simulator sent, for comparison with what the cloud received.
type Stats struct {
	Sessions        int            `json:"sessions"`
	LiveFrames      map[string]int `json:"live_frames"`
	BufferedFrames  map[string]int `json:"buffered_frames"` // captured while disconnected
	LiveOpens       map[string]int `json:"live_opens"`
	LiveCloses      map[string]int `json:"live_closes"`
	ADSBFrames      int            `json:"adsb_frames"`
	HealthFrames    int            `json:"health_frames"`
	BackfillUploads int            `json:"backfill_uploads"`
	BackfillPackets int            `json:"backfill_packets"`
	BackfillErrors  []string       `json:"backfill_errors,omitempty"`
	Resquelched     int            `json:"resquelched"`     // stuck carriers ended by a cloud command
	Beeps           int            `json:"beeps,omitempty"` // latency beeps whose first frame went out live
	ReachedMs       int64          `json:"reached_ms"`      // scenario time reached (all loops)
	Warnings        []string       `json:"warnings,omitempty"`
}

type frame struct {
	seq     uint32
	startTs int64
	packet  []byte
}

type session struct {
	conn    *websocket.Conn
	wmu     sync.Mutex
	welcome chan proto.Welcome
	cancel  context.CancelFunc
}

type runner struct {
	s    *scenario.Scenario
	tl   *timeline.Timeline
	opt  Options
	http *http.Client
	tls  *tls.Config

	mu          sync.Mutex
	stats       Stats
	ring        map[string][]frame // per feed; index == seq (scenario runs never wrap uint32)
	lastAcked   map[string]int64   // per feed, -1 = never
	resquelch   map[string]bool    // command received, applies to the current stuck carrier
	stuckForced map[string]bool    // forced by command: report stuck in health
	pending     sync.WaitGroup

	cur     *session
	seq     map[string]uint32
	carrier map[string]bool // carrier state as captured (live or buffered)
	everUp  bool

	beepBusy []window // scenario carriers on the beep feed (loop-relative)
	beepNext int      // next beep index
}

// Run plays the timeline. It returns when every loop has played and backfills have finished.
func Run(ctx context.Context, s *scenario.Scenario, tl *timeline.Timeline, opt Options) (Stats, error) {
	if opt.Speed <= 0 {
		opt.Speed = 1
	}
	if opt.Loops == 0 {
		opt.Loops = 1
	}
	if opt.FWVersion == "" {
		opt.FWVersion = "squelch-simulator/" + s.Name
	}
	if opt.Logf == nil {
		opt.Logf = func(string, ...any) {}
	}
	tlsCfg := opt.TLS
	if tlsCfg == nil {
		tlsCfg = devpki.ClientTLS(s.Receiver)
	}
	r := &runner{
		s: s, tl: tl, opt: opt, tls: tlsCfg,
		http:        &http.Client{Timeout: 60 * time.Second, Transport: &http.Transport{TLSClientConfig: tlsCfg}},
		ring:        map[string][]frame{},
		lastAcked:   map[string]int64{},
		resquelch:   map[string]bool{},
		stuckForced: map[string]bool{},
		seq:         map[string]uint32{},
		carrier:     map[string]bool{},
		stats: Stats{LiveFrames: map[string]int{}, BufferedFrames: map[string]int{}, LiveOpens: map[string]int{},
			LiveCloses: map[string]int{}, Warnings: tl.Warnings},
	}
	for _, f := range s.Feeds {
		r.lastAcked[f.ID] = -1
	}
	err := r.run(ctx)
	r.pending.Wait()
	r.mu.Lock()
	if r.cur != nil {
		r.cur.wmu.Lock()
		_ = r.cur.conn.Close(websocket.StatusNormalClosure, "scenario complete")
		r.cur.wmu.Unlock()
		r.cur.cancel()
		r.cur = nil
	}
	st := r.stats
	r.mu.Unlock()
	return st, err
}

type window struct{ from, to int64 }

func (r *runner) drops() []window {
	var w []window
	for _, f := range r.s.Faults {
		if f.Kind == scenario.FaultDrop {
			w = append(w, window{int64(f.At * 1000), int64((f.At + f.DurationS) * 1000)})
		}
	}
	sort.Slice(w, func(i, j int) bool { return w[i].from < w[j].from })
	return w
}

func (r *runner) run(ctx context.Context) error {
	drops := r.drops()
	start := time.Now()
	epoch := start.UnixMilli()
	for loop := 0; r.opt.Loops < 0 || loop < r.opt.Loops; loop++ {
		offset := int64(loop) * r.tl.DurationMs
		r.writeTruth(epoch + offset)
		if loop == 0 {
			if err := r.connect(ctx, epoch+offset); err != nil {
				return fmt.Errorf("initial connect: %w", err)
			}
		}
		stuckSkip := map[string]bool{}
		for _, it := range r.loopItems(offset) {
			e := it.Event
			rel := offset + e.T
			if err := r.waitUntil(ctx, start, rel); err != nil {
				return err
			}
			ts := epoch + rel
			down := inWindow(drops, e.T)
			if down && r.cur != nil {
				r.opt.Logf("simulator: %s: uplink dropped at %.1fs", r.s.Name, float64(e.T)/1000)
				r.disconnect()
			}
			if !down && r.cur == nil {
				if err := r.connect(ctx, ts); err != nil {
					return fmt.Errorf("reconnect at %.1fs: %w", float64(e.T)/1000, err)
				}
			}
			if e.Stuck {
				if stuckSkip[e.Feed] {
					if e.Kind == timeline.Close {
						delete(stuckSkip, e.Feed)
					}
					continue
				}
				if r.carrier[e.Feed] && r.takeResquelch(e.Feed) {
					r.emit(ctx, timeline.Event{Kind: timeline.Close, Feed: e.Feed, Reason: proto.CloseCommand}, ts)
					r.mu.Lock()
					r.stats.Resquelched++
					r.stuckForced[e.Feed] = true
					r.mu.Unlock()
					if e.Kind != timeline.Close {
						stuckSkip[e.Feed] = true
					}
					continue
				}
			}
			if sent := r.emit(ctx, e, ts); sent && it.first {
				r.logBeep(it, ts)
			}
			r.mu.Lock()
			r.stats.ReachedMs = rel
			r.mu.Unlock()
		}
		// A loop always ends with every carrier closed (the timeline guarantees it).
		r.mu.Lock()
		r.stats.ReachedMs = offset + r.tl.DurationMs
		r.mu.Unlock()
	}
	return nil
}

func inWindow(ws []window, t int64) bool {
	for _, w := range ws {
		if t >= w.from && t < w.to {
			return true
		}
	}
	return false
}

func (r *runner) waitUntil(ctx context.Context, start time.Time, relMs int64) error {
	target := start.Add(time.Duration(float64(relMs)/r.opt.Speed) * time.Millisecond)
	if d := time.Until(target); d > time.Millisecond {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d):
		}
	}
	return ctx.Err()
}

func (r *runner) takeResquelch(feed string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	v := r.resquelch[feed]
	delete(r.resquelch, feed)
	return v
}

// emit turns an event into a frame and sends it if connected (reported by the result); audio
// always goes to the ring.
func (r *runner) emit(ctx context.Context, e timeline.Event, ts int64) bool {
	var f proto.Frame
	switch e.Kind {
	case timeline.Open:
		r.carrier[e.Feed] = true
		f = proto.CarrierOpen{FeedID: e.Feed, TsMs: ts, RSSIDBFS: e.RSSI}
	case timeline.Close:
		r.carrier[e.Feed] = false
		f = proto.CarrierClose{FeedID: e.Feed, TsMs: ts, Reason: e.Reason}
	case timeline.Audio:
		seq := r.seq[e.Feed]
		r.seq[e.Feed] = seq + 1
		r.mu.Lock()
		r.ring[e.Feed] = append(r.ring[e.Feed], frame{seq: seq, startTs: ts, packet: e.Packet})
		r.mu.Unlock()
		f = proto.Audio{FeedID: e.Feed, Seq: seq, StartTsMs: ts, Opus: e.Packet}
	case timeline.ADSB:
		msgs := make([]proto.ADSBMessage, len(e.ADSB))
		for i, m := range e.ADSB {
			m.TsMs = ts
			msgs[i] = m
		}
		f = proto.ADSB{Messages: msgs}
	case timeline.Health:
		h := *e.Health
		h.Feeds = append([]proto.HealthFeed(nil), e.Health.Feeds...)
		r.mu.Lock()
		for i := range h.Feeds {
			if r.stuckForced[h.Feeds[i].FeedID] {
				h.Feeds[i].StuckSquelch, h.Feeds[i].SquelchOffsetDB = true, 3
			}
		}
		r.mu.Unlock()
		f = h
	}
	if r.cur == nil {
		if e.Kind == timeline.Audio {
			r.mu.Lock()
			r.stats.BufferedFrames[e.Feed]++
			r.mu.Unlock()
		}
		return false
	}
	if err := r.send(ctx, r.cur, f); err != nil {
		r.opt.Logf("simulator: %s: send failed, link down: %v", r.s.Name, err)
		if e.Kind == timeline.Audio {
			r.mu.Lock()
			r.stats.BufferedFrames[e.Feed]++
			r.mu.Unlock()
		}
		r.disconnect()
		return false
	}
	r.mu.Lock()
	switch e.Kind {
	case timeline.Open:
		r.stats.LiveOpens[e.Feed]++
	case timeline.Close:
		r.stats.LiveCloses[e.Feed]++
	case timeline.Audio:
		r.stats.LiveFrames[e.Feed]++
	case timeline.ADSB:
		r.stats.ADSBFrames++
	case timeline.Health:
		r.stats.HealthFrames++
	}
	r.mu.Unlock()
	return true
}

func (r *runner) send(ctx context.Context, s *session, f proto.Frame) error {
	data, text, err := proto.Encode(f, r.opt.Encoding)
	if err != nil {
		return err
	}
	typ := websocket.MessageBinary
	if text {
		typ = websocket.MessageText
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return s.conn.Write(wctx, typ, data)
}

func (r *runner) disconnect() {
	if r.cur == nil {
		return
	}
	r.cur.conn.CloseNow() // abrupt, like losing the uplink
	r.cur.cancel()
	r.mu.Lock()
	r.cur = nil
	r.mu.Unlock()
}

// connect dials with exponential backoff and full jitter (1 s .. 60 s, scaled by speed), sends
// hello, waits for welcome, re-opens carriers that are mid-transmission and offers backfill.
func (r *runner) connect(ctx context.Context, ts int64) error {
	u, err := url.Parse(r.opt.URL)
	if err != nil {
		return err
	}
	q := u.Query()
	q.Set("enc", r.opt.Encoding.String())
	u.RawQuery = q.Encode()

	var conn *websocket.Conn
	backoff := time.Second
	for attempt := 0; ; attempt++ {
		dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		conn, _, err = websocket.Dial(dctx, u.String(), &websocket.DialOptions{HTTPClient: r.http})
		cancel()
		if err == nil {
			break
		}
		if attempt >= 8 || ctx.Err() != nil {
			return err
		}
		sleep := time.Duration(rand.Int63n(int64(backoff))) // full jitter
		r.opt.Logf("simulator: %s: dial failed (%v), retrying in %s", r.s.Name, err, sleep)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(float64(sleep) / r.opt.Speed)):
		}
		backoff = min(backoff*2, 60*time.Second)
	}
	conn.SetReadLimit(4 << 20)
	sctx, cancel := context.WithCancel(ctx)
	s := &session{conn: conn, welcome: make(chan proto.Welcome, 1), cancel: cancel}
	go r.readLoop(sctx, s)

	hello := proto.Hello{ReceiverID: r.s.ReceiverID(), FWVersion: r.opt.FWVersion, ClockSource: "gps", ClockOffsetMs: 3}
	for _, f := range r.s.Feeds {
		hello.Feeds = append(hello.Feeds, proto.HelloFeed{FeedID: f.ID, FrequencyKHz: f.FrequencyKHz})
	}
	if err := r.send(ctx, s, hello); err != nil {
		cancel()
		return err
	}
	select {
	case w := <-s.welcome:
		if w.Config.ADSBBatchIntervalMs != 0 && w.Config.ADSBBatchIntervalMs != 1000 {
			r.opt.Logf("simulator: cloud asked for %d ms ADS-B batches; the simulator batches every 1000 ms", w.Config.ADSBBatchIntervalMs)
		}
	case <-time.After(10 * time.Second):
		cancel()
		conn.CloseNow()
		return errors.New("no welcome within 10 s")
	case <-ctx.Done():
		cancel()
		return ctx.Err()
	}

	r.mu.Lock()
	r.cur = s
	r.stats.Sessions++
	r.mu.Unlock()

	feeds := make([]string, 0, len(r.carrier))
	for id, open := range r.carrier {
		if open {
			feeds = append(feeds, id)
		}
	}
	sort.Strings(feeds)
	for _, id := range feeds {
		if err := r.send(ctx, s, proto.CarrierOpen{FeedID: id, TsMs: ts, RSSIDBFS: -60}); err != nil {
			return err
		}
	}
	if r.everUp {
		if offer := r.offer(); len(offer.Ranges) > 0 {
			r.opt.Logf("simulator: %s: offering %d backfill range(s)", r.s.Name, len(offer.Ranges))
			if err := r.send(ctx, s, offer); err != nil {
				return err
			}
		}
	}
	r.everUp = true
	return nil
}

// offer lists contiguous runs of frames the cloud has not acknowledged.
func (r *runner) offer() proto.BackfillOffer {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out proto.BackfillOffer
	ids := make([]string, 0, len(r.ring))
	for id := range r.ring {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		frames := r.ring[id]
		from := int(r.lastAcked[id] + 1)
		var cur *proto.BackfillRange
		for _, f := range frames[min(from, len(frames)):] {
			if cur != nil && f.startTs-cur.ToMs <= 100 {
				cur.ToMs = f.startTs + 20
				continue
			}
			if cur != nil {
				out.Ranges = append(out.Ranges, *cur)
			}
			cur = &proto.BackfillRange{FeedID: id, FromMs: f.startTs, ToMs: f.startTs + 20}
		}
		if cur != nil {
			out.Ranges = append(out.Ranges, *cur)
		}
	}
	return out
}

func (r *runner) readLoop(ctx context.Context, s *session) {
	for {
		typ, data, err := s.conn.Read(ctx)
		if err != nil {
			return
		}
		f, err := proto.Decode(data, typ == websocket.MessageText)
		if err != nil {
			r.opt.Logf("simulator: undecodable cloud frame: %v", err)
			continue
		}
		switch m := f.(type) {
		case *proto.Welcome:
			select {
			case s.welcome <- *m:
			default:
			}
		case *proto.Ack:
			r.mu.Lock()
			if int64(m.ThroughSeq) > r.lastAcked[m.FeedID] {
				r.lastAcked[m.FeedID] = int64(m.ThroughSeq)
			}
			r.mu.Unlock()
		case *proto.BackfillRequest:
			r.pending.Add(1)
			go func(req proto.BackfillRequest) {
				defer r.pending.Done()
				r.backfill(ctx, s, req)
			}(*m)
		case *proto.Command:
			r.opt.Logf("simulator: %s: command %s %s", r.s.Name, m.Name, m.FeedID)
			if m.Name == proto.CommandResquelch {
				r.mu.Lock()
				r.resquelch[m.FeedID] = true
				r.mu.Unlock()
			}
		}
	}
}

func (r *runner) backfill(ctx context.Context, s *session, req proto.BackfillRequest) {
	fail := func(format string, args ...any) {
		r.mu.Lock()
		r.stats.BackfillErrors = append(r.stats.BackfillErrors, fmt.Sprintf("%s: ", req.UploadID)+fmt.Sprintf(format, args...))
		r.mu.Unlock()
	}
	r.mu.Lock()
	var frames []backfill.Frame
	for _, f := range r.ring[req.FeedID] {
		if f.startTs >= req.FromMs && f.startTs < req.ToMs {
			frames = append(frames, backfill.Frame{Seq: f.seq, StartMs: f.startTs, Opus: f.packet})
		}
	}
	r.mu.Unlock()
	if len(frames) == 0 { // nothing here (silence between transmissions): empty done, no upload
		empty := sha256.Sum256(nil)
		if err := r.send(ctx, s, proto.BackfillDone{UploadID: req.UploadID, FeedID: req.FeedID, FromMs: req.FromMs, ToMs: req.ToMs, SHA256: hex.EncodeToString(empty[:])}); err != nil {
			fail("backfill_done: %v", err)
		}
		return
	}
	file, err := backfill.Build(req.FeedID, frames)
	if err != nil {
		fail("encode: %v", err)
		return
	}
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPut, req.PutURL, bytes.NewReader(file))
	if err != nil {
		fail("request: %v", err)
		return
	}
	hreq.Header.Set("Content-Type", "audio/ogg")
	resp, err := r.http.Do(hreq)
	if err != nil {
		fail("upload: %v", err)
		return
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		fail("upload: HTTP %d", resp.StatusCode)
		return
	}
	sum := sha256.Sum256(file)
	done := proto.BackfillDone{UploadID: req.UploadID, FeedID: req.FeedID, FromMs: req.FromMs, ToMs: req.ToMs, Bytes: int64(len(file)), SHA256: hex.EncodeToString(sum[:])}
	if err := r.send(ctx, s, done); err != nil {
		fail("backfill_done: %v", err)
		return
	}
	r.mu.Lock()
	r.stats.BackfillUploads++
	r.stats.BackfillPackets += len(frames)
	r.mu.Unlock()
}

func (r *runner) writeTruth(epoch int64) {
	if r.opt.Truth == nil {
		return
	}
	enc := json.NewEncoder(r.opt.Truth)
	for _, t := range r.tl.Truth {
		t.StartMs += epoch
		t.EndMs += epoch
		_ = enc.Encode(struct {
			Scenario string `json:"scenario"`
			timeline.Truth
		}{r.s.Name, t})
	}
}
