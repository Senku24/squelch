package daemon

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/squelch/squelch/packages/edgekit/backfill"
	"github.com/squelch/squelch/packages/edgekit/proto"
	"github.com/squelch/squelch/services/edge/internal/config"
	"github.com/squelch/squelch/services/edge/internal/input"
	"github.com/squelch/squelch/services/edge/internal/opus"
	"github.com/squelch/squelch/services/edge/internal/ring"
	"github.com/squelch/squelch/services/edge/internal/squelch"
	"github.com/squelch/squelch/services/edge/internal/uplink"
)

const maxCarrierHistory = 2000

// CarrierRecord is one carrier as the edge detected it.
type CarrierRecord struct {
	OpenMs   int64  `json:"open_ms"`
	CloseMs  int64  `json:"close_ms"`
	Frames   int    `json:"frames"`
	FirstSeq uint32 `json:"first_seq"`
	Reason   string `json:"reason"`
	TraceID  string `json:"trace_id"`
}

// channel is one feed's pipeline: input -> sample clock -> squelch -> Opus -> ring + uplink.
// Everything after the input runs on the input goroutine, in frame order.
type channel struct {
	feed     config.Feed
	src      input.Source
	stall    time.Duration
	maxDrift int64
	sq       *squelch.Squelch
	enc      *opus.Encoder
	ring     *ring.Ring
	up       *uplink.Uplink
	log      *slog.Logger

	restart chan struct{}
	cmds    chan func()

	// sample clock
	anchorPending bool
	anchorMs      int64
	n             int64
	lastTs        int64
	seq           uint32

	// current carrier
	cur *CarrierRecord

	mu       sync.Mutex
	carriers []CarrierRecord
	total    int

	framesIn      atomic.Uint64
	framesEncoded atomic.Uint64
	ringErrors    atomic.Uint64
	encodeErrors  atomic.Uint64
	restarts      atomic.Uint64
	lastFrame     atomic.Int64 // wall clock unix ms
	lastLoop      atomic.Int64 // wall clock unix ms of the last start/restart/frame
	anchor        atomic.Int64
}

func newChannel(f config.Feed, sq config.Squelch, maxDrift int64, r *ring.Ring, up *uplink.Uplink, log *slog.Logger) (*channel, error) {
	src, err := input.New(f)
	if err != nil {
		return nil, err
	}
	enc, err := opus.NewEncoder()
	if err != nil {
		return nil, err
	}
	c := &channel{
		feed: f, src: src, stall: time.Duration(f.Input.StallS * float64(time.Second)), maxDrift: maxDrift,
		sq: squelch.New(sq), enc: enc, ring: r, up: up,
		log:     log.With("feed_id", f.ID, "feed", f.Label),
		restart: make(chan struct{}, 1), cmds: make(chan func(), 16),
	}
	// Continue numbering and time after a restart.
	if seq, last, ok := r.Last(f.ID); ok {
		c.seq, c.lastTs = seq+1, last
	}
	return c, nil
}

func (c *channel) run(ctx context.Context) {
	defer c.enc.Close()
	c.lastLoop.Store(time.Now().UnixMilli())
	input.Run(ctx, c.src, c.stall, c.log, input.Handler{
		Start: func() {
			c.anchorPending = true
			c.lastLoop.Store(time.Now().UnixMilli())
			c.log.Info("input started", "source", c.src.String())
		},
		Frame: c.frame,
		Restart: func(err error) {
			c.restarts.Add(1)
			c.lastLoop.Store(time.Now().UnixMilli())
			// A carrier cannot survive an input restart.
			if c.cur != nil {
				c.handle(squelch.Event{Kind: squelch.Close, TsMs: c.lastTs + squelch.FrameMs, Reason: proto.CloseSquelch})
			}
			c.sq.Reset()
		},
	}, c.restart)
}

// frame handles one 20 ms PCM frame from the input.
func (c *channel) frame(pcm []int16) {
	now := time.Now().UnixMilli()
	c.framesIn.Add(1)
	c.lastFrame.Store(now)
	c.lastLoop.Store(now)
	for {
		select {
		case f := <-c.cmds:
			f()
			continue
		default:
		}
		break
	}
	ts := c.clock(now)
	c.sq.Process(ts, pcm, c.handle)
}

// clock stamps frames by sample count from an anchor taken when the input (re)starts. It never
// goes backwards; with maxDrift > 0 it re-anchors to the system clock while the squelch is closed.
func (c *channel) clock(now int64) int64 {
	if c.anchorPending {
		c.setAnchor(now)
	}
	ts := c.anchorMs + c.n*squelch.FrameMs
	if c.maxDrift > 0 && c.cur == nil && abs(ts-now) > c.maxDrift {
		c.log.Warn("sample clock drifted; re-anchoring", "drift_ms", ts-now)
		c.setAnchor(now)
		ts = c.anchorMs
	}
	c.n++
	c.lastTs = ts
	return ts
}

func (c *channel) setAnchor(now int64) {
	c.anchorMs = max(now, c.lastTs+squelch.FrameMs)
	c.n = 0
	c.anchorPending = false
	c.anchor.Store(c.anchorMs)
}

func abs(v int64) int64 { // shared by channel and daemon
	if v < 0 {
		return -v
	}
	return v
}

func (c *channel) handle(e squelch.Event) {
	switch e.Kind {
	case squelch.Open:
		if err := c.enc.Reset(); err != nil {
			c.log.Error("opus reset", "err", err)
		}
		c.cur = &CarrierRecord{OpenMs: e.TsMs, FirstSeq: c.seq, TraceID: newTraceID()}
		c.up.Open(c.feed.ID, e.TsMs, e.RSSI, c.cur.TraceID)
		c.log.Info("carrier open", "trace_id", c.cur.TraceID, "ts_ms", e.TsMs, "rssi_dbfs", round1(e.RSSI))
	case squelch.Frame:
		pkt, err := c.enc.Encode(e.PCM)
		if err != nil {
			c.encodeErrors.Add(1)
			c.log.Error("opus encode", "err", err)
			return
		}
		f := backfill.Frame{Seq: c.seq, StartMs: e.TsMs, Opus: pkt}
		c.seq++
		c.framesEncoded.Add(1)
		if c.cur != nil {
			c.cur.Frames++
		}
		if err := c.ring.Append(c.feed.ID, f); err != nil {
			if c.ringErrors.Add(1)%500 == 1 {
				c.log.Error("ring buffer append failed; live audio continues", "err", err)
			}
		}
		c.up.Audio(c.feed.ID, f)
	case squelch.Close:
		c.up.Close(c.feed.ID, e.TsMs, e.Reason)
		if c.cur == nil {
			return
		}
		c.cur.CloseMs, c.cur.Reason = e.TsMs, e.Reason
		lvl := slog.LevelInfo
		if e.Reason == proto.CloseForcedResquelch {
			lvl = slog.LevelWarn
		}
		c.log.Log(context.Background(), lvl, "carrier close", "trace_id", c.cur.TraceID, "reason", e.Reason,
			"duration_ms", e.TsMs-c.cur.OpenMs, "frames", c.cur.Frames)
		c.mu.Lock()
		c.carriers = append(c.carriers, *c.cur)
		if len(c.carriers) > maxCarrierHistory {
			c.carriers = c.carriers[len(c.carriers)-maxCarrierHistory:]
		}
		c.total++
		c.mu.Unlock()
		c.cur = nil
	}
}

// do runs f on the channel goroutine before the next frame.
func (c *channel) do(f func()) bool {
	select {
	case c.cmds <- f:
		return true
	default:
		return false
	}
}

func newTraceID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }
