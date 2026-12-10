// Package writer stores transmissions durably, one sequential worker per feed:
// segment (carrier + VAD) → Ogg Opus → object storage → transmission row → transmissions.closed.
// The order follows docs/BACKEND.md §6 ("audio upload first, then the row, then publish").
// Writes are idempotent: the transmission id is a hash of feed and start time.
package writer

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/squelch/squelch/packages/edgekit/backfill"
	"github.com/squelch/squelch/services/ingest/internal/bus"
	"github.com/squelch/squelch/services/ingest/internal/metrics"
	"github.com/squelch/squelch/services/ingest/internal/objstore"
	"github.com/squelch/squelch/services/ingest/internal/segment"
	"github.com/squelch/squelch/services/ingest/internal/store"
)

// Sources.
const (
	Live     = "live"
	Backfill = "backfill"
)

// ErrBacklog means the feed's queue is full.
var ErrBacklog = errors.New("writer: feed queue full")

// TxID is hex(sha256(feed_id || start_ts_ms))[0:32] (db/schema.sql).
func TxID(feedID string, startMs int64) string {
	h := sha256.Sum256([]byte(feedID + strconv.FormatInt(startMs, 10)))
	return hex.EncodeToString(h[:])[:32]
}

// ObjectKey is audio/{feed}/{yyyy}/{mm}/{dd}/{transmission_id}.ogg (UTC date of the start).
func ObjectKey(feedID, id string, startMs int64) string {
	return fmt.Sprintf("audio/%s/%s/%s.ogg", feedID, time.UnixMilli(startMs).UTC().Format("2006/01/02"), id)
}

// Job is a batch of contiguous frames from one feed.
type Job struct {
	FeedID        string
	TraceID       string // carrier trace id (live); minted per transmission when empty
	Source        string
	ClockOffsetMs int64            // receiver time - offset = stored time
	Frames        []backfill.Frame // receiver time, seq order
	// Done is called on the worker goroutine once every transmission of the job is stored
	// (err nil) or the job failed after retries.
	Done func(written []store.Transmission, err error)
}

// Closed is the transmissions.closed payload (contracts/events.md).
type Closed struct {
	SchemaVersion  int    `json:"schema_version"`
	TransmissionID string `json:"transmission_id"`
	FeedID         string `json:"feed_id"`
	StartTs        string `json:"start_ts"`
	EndTs          string `json:"end_ts"`
	AudioURI       string `json:"audio_uri"`
	Source         string `json:"source"`
}

// TimeFormat is the RFC 3339 millisecond UTC format used on topics.
const TimeFormat = "2006-01-02T15:04:05.000Z"

// Writer owns the per-feed workers.
type Writer struct {
	st         store.Store
	obj        objstore.Store
	pub        *bus.Publisher
	log        *slog.Logger
	newDecoder func() (segment.Decoder, error)
	ctx        context.Context
	cancel     context.CancelFunc

	mu      sync.Mutex
	workers map[string]chan Job
	wg      sync.WaitGroup
	closed  bool

	Retries  int           // attempts per transmission (default 5)
	MinRetry time.Duration // first retry delay (default 250 ms)
}

// New returns a writer. newDecoder enables VAD splitting (nil disables it).
func New(st store.Store, obj objstore.Store, pub *bus.Publisher, newDecoder func() (segment.Decoder, error), log *slog.Logger) *Writer {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Writer{st: st, obj: obj, pub: pub, log: log, newDecoder: newDecoder, ctx: ctx, cancel: cancel,
		workers: map[string]chan Job{}, Retries: 5, MinRetry: 250 * time.Millisecond}
}

// Submit queues a job; ErrBacklog if the feed's queue is full.
func (w *Writer) Submit(j Job) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return errors.New("writer: closed")
	}
	q := w.workers[j.FeedID]
	if q == nil {
		q = make(chan Job, 512)
		w.workers[j.FeedID] = q
		w.wg.Add(1)
		go w.run(q)
	}
	select {
	case q <- j:
		return nil
	default:
		return ErrBacklog
	}
}

// Flush waits until every job submitted for feedID before the call is done.
func (w *Writer) Flush(ctx context.Context, feedID string) error {
	done := make(chan struct{})
	if err := w.Submit(Job{FeedID: feedID, Done: func([]store.Transmission, error) { close(done) }}); err != nil {
		return err
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close finishes queued jobs (up to timeout) and stops the workers.
func (w *Writer) Close(timeout time.Duration) {
	w.mu.Lock()
	if !w.closed {
		w.closed = true
		for _, q := range w.workers {
			close(q)
		}
	}
	w.mu.Unlock()
	done := make(chan struct{})
	go func() { w.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(timeout):
		w.log.Warn("writer closed with pending jobs")
	}
	w.cancel()
}

func (w *Writer) run(q chan Job) {
	defer w.wg.Done()
	for j := range q {
		var written []store.Transmission
		var err error
		if len(j.Frames) > 0 {
			written, err = w.store(j)
		}
		if j.Done != nil {
			j.Done(written, err)
		}
	}
}

func (w *Writer) store(j Job) ([]store.Transmission, error) {
	var out []store.Transmission
	for i, piece := range segment.Split(j.Frames, w.newDecoder) {
		trace := j.TraceID
		if trace == "" || i > 0 {
			trace = newTraceID()
		}
		var t store.Transmission
		var err error
		delay := w.MinRetry
		for attempt := 1; ; attempt++ {
			start := time.Now()
			if t, err = w.write(j, piece, trace); err == nil {
				metrics.WriteSeconds.Observe(time.Since(start).Seconds())
				break
			}
			if attempt >= w.Retries || w.ctx.Err() != nil {
				metrics.WriteFailures.Inc()
				w.log.Error("transmission write failed", "feed_id", j.FeedID, "trace_id", trace, "source", j.Source, "frames", len(piece), "err", err)
				return out, err
			}
			w.log.Warn("transmission write failed; retrying", "feed_id", j.FeedID, "trace_id", trace, "attempt", attempt, "err", err)
			select {
			case <-time.After(delay):
			case <-w.ctx.Done():
			}
			delay = min(delay*2, 4*time.Second)
		}
		out = append(out, t)
	}
	return out, nil
}

func (w *Writer) write(j Job, piece []backfill.Frame, trace string) (store.Transmission, error) {
	ctx, cancel := context.WithTimeout(w.ctx, 30*time.Second)
	defer cancel()
	stored := make([]backfill.Frame, len(piece))
	for i, f := range piece {
		f.StartMs -= j.ClockOffsetMs
		stored[i] = f
	}
	startMs := stored[0].StartMs
	t := store.Transmission{
		ID: TxID(j.FeedID, startMs), FeedID: j.FeedID, StartMs: startMs, EndMs: startMs + int64(len(stored))*segment.FrameMs,
		ClockOffsetMs: j.ClockOffsetMs, Frames: len(stored), TraceID: trace, Source: j.Source,
	}
	ogg, err := backfill.Build(j.FeedID, stored)
	if err != nil {
		return t, err
	}
	if t.AudioURI, err = w.obj.Put(ctx, ObjectKey(j.FeedID, t.ID, startMs), ogg, "audio/ogg"); err != nil {
		return t, fmt.Errorf("upload: %w", err)
	}
	inserted, err := w.st.InsertTransmission(ctx, t)
	if err != nil {
		return t, fmt.Errorf("insert: %w", err)
	}
	if inserted {
		metrics.Transmissions.WithLabelValues(j.Source).Inc()
		if j.Source == Backfill {
			metrics.BackfillFrames.Add(float64(t.Frames))
		}
	}
	// Publish even when the row already existed: a previous attempt may have stopped before
	// publishing, and consumers are idempotent.
	msg, err := bus.JSON(bus.TopicTransmissionsClosed, j.FeedID, trace, Closed{
		SchemaVersion: 1, TransmissionID: t.ID, FeedID: j.FeedID, AudioURI: t.AudioURI, Source: j.Source,
		StartTs: time.UnixMilli(t.StartMs).UTC().Format(TimeFormat), EndTs: time.UnixMilli(t.EndMs).UTC().Format(TimeFormat),
	})
	if err != nil {
		return t, err
	}
	w.pub.Publish(msg)
	w.log.Info("transmission stored", "feed_id", j.FeedID, "transmission_id", t.ID, "trace_id", trace, "source", j.Source,
		"frames", t.Frames, "duplicate", !inserted)
	return t, nil
}

func newTraceID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
