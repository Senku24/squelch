// Package packager turns one feed's live record stream into LL-HLS parts for both codec
// variants (contracts/relay.md §3): Opus packets unchanged in fMP4, and an AAC-LC fallback
// re-encoded through ffmpeg. The Opus path never depends on the AAC path.
package packager

import (
	"context"
	"encoding/binary"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/squelch/squelch/packages/edgekit/livestream"
	"github.com/squelch/squelch/packages/edgekit/opus"
	"github.com/squelch/squelch/services/relay/internal/aacenc"
	"github.com/squelch/squelch/services/relay/internal/metrics"
	"github.com/squelch/squelch/services/relay/internal/mp4"
	"github.com/squelch/squelch/services/relay/internal/timeline"
	"github.com/squelch/squelch/services/relay/internal/track"
)

// Codec variant names (URL path segment and metric label).
const (
	CodecOpus = "opus"
	CodecAAC  = "aac"
)

const (
	opusTimescale  = 48000
	opusFrameTicks = 960                                        // 20 ms at 48 kHz
	opusPartTicks  = opusFrameTicks * timeline.SlotsPerPart     // 400 ms
	aacPartTicks   = aacenc.SampleRate * timeline.PartMs / 1000 // 6400
	pcmPartBytes   = opus.FrameSamples * 2 * timeline.SlotsPerPart
)

// Clock is the time source (faked in tests).
type Clock interface{ Now() time.Time }

// Config tunes the packager.
type Config struct {
	JitterMs     int64         // contract: 200
	Retention    time.Duration // contract: 120 s
	TickInterval time.Duration // how often parts are published (default 10 ms)
	FFmpeg       string        // resolved ffmpeg path; "" disables the AAC variant
	AACBackoff   time.Duration // first AAC restart delay (doubles to 30 s)
}

// Shared is state common to every feed.
type Shared struct {
	Silence  []byte // one 20 ms Opus packet of digital silence
	OpusInit []byte
	AACInit  []byte
}

// NewShared encodes the silence packet and builds both init segments.
func NewShared() (*Shared, error) {
	enc, err := opus.NewEncoder()
	if err != nil {
		return nil, err
	}
	defer enc.Close()
	silence, err := enc.Encode(make([]int16, opus.FrameSamples))
	if err != nil {
		return nil, err
	}
	oi, err := mp4.Init(mp4.Track{Codec: mp4.Opus, Timescale: opusTimescale, SampleRate: opusTimescale, Channels: 1,
		InputSampleRate: opus.SampleRate})
	if err != nil {
		return nil, err
	}
	ai, err := mp4.Init(mp4.Track{Codec: mp4.AAC, Timescale: aacenc.SampleRate, SampleRate: aacenc.SampleRate, Channels: 1,
		AudioSpecificConfig: aacenc.AudioSpecificConfig, MaxBitrate: 48000, AvgBitrate: aacenc.Bitrate})
	if err != nil {
		return nil, err
	}
	return &Shared{Silence: silence, OpusInit: oi, AACInit: ai}, nil
}

// Feed packages one feed.
type Feed struct {
	ID   string
	Opus *track.Track
	AAC  *track.Track // nil when the AAC fallback is disabled (no ffmpeg)

	cfg    Config
	shared *Shared
	clock  Clock
	m      *metrics.Metrics
	log    *slog.Logger

	mu         sync.Mutex
	tl         *timeline.Timeline
	dec        *opus.Decoder
	pipe       *aacPipe
	aacNext    time.Time
	aacBackoff time.Duration
	ctx        context.Context
}

// New creates a feed packager whose timeline starts at the next segment boundary. ctx bounds
// the feed's lifetime (the AAC encoder process is tied to it).
func New(ctx context.Context, id string, cfg Config, shared *Shared, clock Clock, m *metrics.Metrics, log *slog.Logger) (*Feed, error) {
	if cfg.TickInterval <= 0 {
		cfg.TickInterval = 10 * time.Millisecond
	}
	if cfg.AACBackoff <= 0 {
		cfg.AACBackoff = time.Second
	}
	capacity := int(cfg.Retention / (timeline.PartMs * time.Millisecond))
	f := &Feed{
		ID: id, ctx: ctx, cfg: cfg, shared: shared, clock: clock, m: m, log: log.With("feed_id", id),
		Opus:       track.New(opusTimescale, shared.OpusInit, capacity),
		aacBackoff: cfg.AACBackoff,
		tl: timeline.New(timeline.Config{
			JitterMs: cfg.JitterMs, MaxAheadMs: 1000, BacklogMs: cfg.Retention.Milliseconds(),
		}, clock.Now().UnixMilli()),
	}
	if cfg.FFmpeg != "" {
		dec, err := opus.NewDecoder()
		if err != nil {
			return nil, err
		}
		f.dec = dec
		f.AAC = track.New(aacenc.SampleRate, shared.AACInit, capacity)
	}
	return f, nil
}

// Record handles one upstream record that arrived at at.
func (f *Feed) Record(rec livestream.Record, at time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch rec.Kind {
	case livestream.Open:
		f.tl.Open()
	case livestream.Close:
		f.tl.Close()
	case livestream.Audio:
		if FrameDuration(rec.Payload) != 20*time.Millisecond {
			f.m.DroppedFrames.WithLabelValues(f.ID, "bad_packet").Inc()
			return
		}
		switch _, r := f.tl.Push(rec.Payload, at.UnixMilli()); r {
		case timeline.Reanchored:
			f.m.LateFrames.WithLabelValues(f.ID).Inc()
		case timeline.DroppedAhead:
			f.m.DroppedFrames.WithLabelValues(f.ID, "ahead").Inc()
		}
	}
}

// Disconnected ends the current carrier when the upstream connection drops.
func (f *Feed) Disconnected() {
	f.mu.Lock()
	f.tl.Close()
	f.mu.Unlock()
}

// Run publishes parts until the feed's context ends, then releases everything.
func (f *Feed) Run() {
	t := time.NewTicker(f.cfg.TickInterval)
	defer t.Stop()
	for {
		select {
		case <-f.ctx.Done():
			f.mu.Lock()
			f.stopPipe()
			if f.dec != nil {
				f.dec.Close()
				f.dec = nil
			}
			f.mu.Unlock()
			f.Opus.Close()
			if f.AAC != nil {
				f.AAC.Close()
			}
			return
		case <-t.C:
			f.Tick()
		}
	}
}

// Tick publishes every part that is due at the clock's current time.
func (f *Feed) Tick() {
	now := f.clock.Now()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ctx.Err() != nil {
		return
	}
	parts, skipped := f.tl.Advance(now.UnixMilli())
	if skipped {
		f.m.Discontinuities.WithLabelValues(f.ID).Inc()
		f.log.Warn("packager fell behind; skipped ahead", "component", "relay")
		if f.pipe != nil {
			f.stopPipe()
			f.AAC.Reset()
		}
	}
	for _, p := range parts {
		pkts := make([][]byte, len(p.Packets))
		for i, pk := range p.Packets {
			if pk == nil {
				pk = f.shared.Silence
			}
			pkts[i] = pk
		}
		start := p.Index * opusPartTicks
		f.Opus.Publish(track.Part{Index: p.Index, Start: start, Dur: opusPartTicks,
			Data: mp4.Fragment(uint32(p.Index), uint64(start), opusFrameTicks, pkts)})
		f.m.PartsPublished.WithLabelValues(f.ID, CodecOpus).Inc()
		if p.Silence > 0 {
			f.m.SilenceFrames.WithLabelValues(f.ID).Add(float64(p.Silence))
		}
		if f.AAC != nil {
			f.feedAAC(p.Index, pkts, now)
		}
	}
}

// ---- AAC fallback

type aacPipe struct {
	enc        *aacenc.Encoder
	startTicks int64 // media time of the first PCM sample (16 kHz ticks)
	dead       atomic.Bool
}

// feedAAC decodes one published part and hands its PCM to ffmpeg. Called with f.mu held.
func (f *Feed) feedAAC(index int64, pkts [][]byte, now time.Time) {
	pcm := make([]byte, 0, pcmPartBytes)
	for _, pk := range pkts {
		s, err := f.dec.Decode(pk)
		if err != nil {
			s, _ = f.dec.Decode(nil) // concealment keeps the timeline intact
		}
		s = fitFrame(s)
		for _, v := range s {
			pcm = binary.LittleEndian.AppendUint16(pcm, uint16(v))
		}
	}
	if f.pipe == nil {
		// (Re)start only on a segment boundary, so AAC segments are whole from the start.
		if index%timeline.PartsPerSegment != 0 || now.Before(f.aacNext) {
			return
		}
		enc, err := aacenc.Start(f.ctx, f.cfg.FFmpeg, 64, f.log)
		if err != nil {
			f.log.Error("start aac encoder", "component", "relay", "err", err)
			f.backoffAAC(now)
			return
		}
		f.pipe = &aacPipe{enc: enc, startTicks: index * aacPartTicks}
		go f.drainAAC(f.pipe)
	}
	if !f.pipe.enc.Write(pcm) {
		f.log.Warn("aac encoder stalled; restarting", "component", "relay")
		f.stopPipe()
		f.AAC.Reset()
		f.backoffAAC(now)
	}
}

func (f *Feed) backoffAAC(now time.Time) {
	f.aacNext = now.Add(f.aacBackoff)
	f.aacBackoff = min(2*f.aacBackoff, 30*time.Second)
	f.m.AACRestarts.WithLabelValues(f.ID).Inc()
}

// stopPipe stops the current encoder. Called with f.mu held.
func (f *Feed) stopPipe() {
	if f.pipe != nil {
		f.pipe.dead.Store(true)
		f.pipe.enc.Close()
		f.pipe = nil
	}
}

// drainAAC groups the encoder's frames into parts. AAC frame k starts at
// startTicks - Priming + k*1024; a part holds the frames that start inside its nominal
// 400 ms window, so boundaries fall on the first frame at or after the nominal time.
func (f *Feed) drainAAC(p *aacPipe) {
	var (
		k        int64
		cur      int64 = -1
		curStart int64
		frames   [][]byte
		parts    int
	)
	for fr := range p.enc.Frames() {
		t := p.startTicks - aacenc.Priming + k*aacenc.FrameSamples
		k++
		if t < p.startTicks {
			continue // encoder priming
		}
		idx := t / aacPartTicks
		if cur >= 0 && idx != cur {
			part := track.Part{Index: cur, Start: curStart, Dur: int64(len(frames)) * aacenc.FrameSamples,
				Data: mp4.Fragment(uint32(cur), uint64(curStart), aacenc.FrameSamples, frames)}
			frames = nil
			// Publish under f.mu so a pipe that was just stopped (and the track reset) cannot
			// slip a stale part in after the reset.
			f.mu.Lock()
			if f.pipe == p && !p.dead.Load() {
				f.AAC.Publish(part)
				f.m.PartsPublished.WithLabelValues(f.ID, CodecAAC).Inc()
				if parts++; parts == 25 {
					f.aacBackoff = f.cfg.AACBackoff // healthy for 10 s
				}
			}
			f.mu.Unlock()
		}
		if len(frames) == 0 {
			curStart = t
		}
		cur = idx
		frames = append(frames, fr)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.pipe == p { // exited on its own
		f.log.Warn("aac encoder exited; restarting", "component", "relay")
		f.pipe = nil
		f.AAC.Reset()
		f.backoffAAC(f.clock.Now())
	}
}

func fitFrame(s []int16) []int16 {
	switch {
	case len(s) == opus.FrameSamples:
		return s
	case len(s) > opus.FrameSamples:
		return s[:opus.FrameSamples]
	default:
		return append(s, make([]int16, opus.FrameSamples-len(s))...)
	}
}

// FrameDuration is the duration of an Opus packet from its TOC (RFC 6716 §3.1), 0 if invalid.
func FrameDuration(pkt []byte) time.Duration {
	if len(pkt) == 0 {
		return 0
	}
	cfg := pkt[0] >> 3
	var us int // frame duration in µs
	switch {
	case cfg < 12: // SILK
		us = [4]int{10000, 20000, 40000, 60000}[cfg&3]
	case cfg < 16: // hybrid
		us = [2]int{10000, 20000}[cfg&1]
	default: // CELT
		us = [4]int{2500, 5000, 10000, 20000}[cfg&3]
	}
	var n int
	switch pkt[0] & 3 {
	case 0:
		n = 1
	case 1, 2:
		n = 2
	default:
		if len(pkt) < 2 {
			return 0
		}
		n = int(pkt[1] & 0x3F)
	}
	return time.Duration(n*us) * time.Microsecond
}
