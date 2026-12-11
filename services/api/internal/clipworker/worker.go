// Package clipworker renders queued clips (WP9): it leases a pending clip (SKIP LOCKED, so
// any number of replicas can run), concatenates the window's transmission audio (Ogg Opus from
// S3) into an AAC .m4a with ffmpeg, optionally renders a square captioned MP4 in the comic
// style (docs/DESIGN_SYSTEM.md), uploads both under clips/{id}/ and marks the clip ready.
// Failures retry with backoff, then mark the clip failed. It runs inside the API
// (CLIP_WORKER_ENABLED) or as cmd/clipworker.
package clipworker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/squelch/squelch/services/api/internal/objstore"
	"github.com/squelch/squelch/services/api/internal/store"
)

var (
	rendered = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "clips_rendered_total",
		Help: "Clip renders by result: ok, retry, failed."}, []string{"result"})
	renderSeconds = prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "clip_render_seconds",
		Help: "Clip render time by output (audio, video).", Buckets: []float64{.5, 1, 2, 5, 10, 20, 40, 80, 160}}, []string{"output"})
	clipBytes = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "clip_bytes_uploaded_total",
		Help: "Bytes of rendered clips uploaded by output."}, []string{"output"})
)

// Metrics are the worker's collectors.
func Metrics() []prometheus.Collector {
	return []prometheus.Collector{rendered, renderSeconds, clipBytes}
}

// Config tunes the worker.
type Config struct {
	FFmpeg           string        // ffmpeg binary (FFMPEG_PATH)
	FontsDir         string        // CLIP_FONTS_DIR: Bangers and Inter for captions (empty: system fonts)
	AppName          string        // APP_NAME wordmark on videos
	Concurrency      int           // parallel renders per process
	Poll             time.Duration // queue poll interval when idle
	Lease            time.Duration // render lease; an expired lease is re-claimed
	MaxAttempts      int
	AudioRetention   time.Duration // transmissions older than this have no audio (retention)
	TmpDir           string
	MaxTransmissions int
}

func (c *Config) defaults() {
	if c.FFmpeg == "" {
		c.FFmpeg = "ffmpeg"
	}
	if c.AppName == "" {
		c.AppName = "Squelch"
	}
	if c.Concurrency <= 0 {
		c.Concurrency = 1
	}
	if c.Poll <= 0 {
		c.Poll = 2 * time.Second
	}
	if c.Lease <= 0 {
		c.Lease = 10 * time.Minute
	}
	if c.MaxAttempts <= 0 {
		c.MaxAttempts = 3
	}
	if c.AudioRetention <= 0 {
		c.AudioRetention = 30 * 24 * time.Hour
	}
	if c.MaxTransmissions <= 0 {
		c.MaxTransmissions = 300
	}
}

// Worker renders clips.
type Worker struct {
	st  *store.PG
	obj *objstore.Store
	cfg Config
	log *slog.Logger
}

// New returns a worker.
func New(st *store.PG, obj *objstore.Store, cfg Config, log *slog.Logger) *Worker {
	cfg.defaults()
	return &Worker{st: st, obj: obj, cfg: cfg, log: log.With("component", "clipworker")}
}

// Run renders until ctx ends.
func (w *Worker) Run(ctx context.Context) {
	if _, err := exec.LookPath(w.cfg.FFmpeg); err != nil {
		w.log.Error("ffmpeg not found; clips stay pending", "ffmpeg", w.cfg.FFmpeg, "err", err)
	}
	done := make(chan struct{})
	for range w.cfg.Concurrency {
		go func() {
			defer func() { done <- struct{}{} }()
			w.loop(ctx)
		}()
	}
	for range w.cfg.Concurrency {
		<-done
	}
}

func (w *Worker) loop(ctx context.Context) {
	for ctx.Err() == nil {
		worked, err := w.Once(ctx)
		if err != nil && ctx.Err() == nil {
			w.log.Warn("clip queue", "err", err)
		}
		if !worked {
			select {
			case <-ctx.Done():
			case <-time.After(w.cfg.Poll):
			}
		}
	}
}

// Once renders at most one clip; worked is false when the queue was empty.
func (w *Worker) Once(ctx context.Context) (bool, error) {
	c, err := w.st.ClaimClip(ctx, w.cfg.Lease)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	log := w.log.With("clip_id", c.ID, "feed_id", c.FeedID, "attempt", c.Attempts)
	if c.Attempts > w.cfg.MaxAttempts {
		rendered.WithLabelValues("failed").Inc()
		return true, w.st.FailClip(ctx, c.ID, "gave up after repeated failures", true, 0)
	}
	start := time.Now()
	err = w.render(ctx, c)
	var perm permanent
	switch {
	case err == nil:
		rendered.WithLabelValues("ok").Inc()
		log.Info("clip ready", "latency_ms", time.Since(start).Milliseconds())
		return true, nil
	case errors.As(err, &perm) || c.Attempts >= w.cfg.MaxAttempts:
		rendered.WithLabelValues("failed").Inc()
		log.Warn("clip failed", "err", err)
		return true, w.st.FailClip(context.WithoutCancel(ctx), c.ID, err.Error(), true, 0)
	default:
		rendered.WithLabelValues("retry").Inc()
		backoff := time.Duration(c.Attempts*c.Attempts) * 30 * time.Second
		log.Warn("clip render failed; will retry", "err", err, "retry_in_s", backoff.Seconds())
		return true, w.st.FailClip(context.WithoutCancel(ctx), c.ID, err.Error(), false, backoff)
	}
}

// permanent errors are not retried.
type permanent struct{ msg string }

func (p permanent) Error() string { return p.msg }

func (w *Worker) render(ctx context.Context, c store.Clip) error {
	txs, err := w.st.History(ctx, c.FeedID, c.From, c.To, w.cfg.MaxTransmissions)
	if err != nil {
		return err
	}
	horizon := time.Now().Add(-w.cfg.AudioRetention)
	kept := txs[:0]
	for _, t := range txs {
		if !t.StartTs.Before(horizon) {
			kept = append(kept, t)
		}
	}
	placed, total := Layout(kept)
	if len(placed) == 0 {
		return permanent{"no audio in this window"}
	}
	dir, err := os.MkdirTemp(w.cfg.TmpDir, "clip-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	for _, p := range placed {
		key, err := w.obj.Key(*p.Tx.AudioURI)
		if err != nil {
			return permanent{fmt.Sprintf("transmission %s audio is not in this bucket", p.Tx.ID)}
		}
		if err := w.obj.GetFile(ctx, key, filepath.Join(dir, fmt.Sprintf("in%d.ogg", p.Input))); err != nil {
			if errors.Is(err, objstore.ErrNotFound) {
				return permanent{fmt.Sprintf("transmission %s audio is gone", p.Tx.ID)}
			}
			return err
		}
	}
	t0 := time.Now()
	if err := w.ffmpeg(ctx, dir, AudioArgs(placed, total, "audio.m4a")); err != nil {
		return err
	}
	renderSeconds.WithLabelValues("audio").Observe(time.Since(t0).Seconds())
	audioURI, err := w.upload(ctx, dir, "audio.m4a", "clips/"+c.ID+"/audio.m4a", "audio/mp4", "audio")
	if err != nil {
		return err
	}
	var videoURI *string
	if c.WithVideo {
		ass := BuildASS(placed, total, c.FeedLabel, c.From, w.cfg.AppName)
		if err := os.WriteFile(filepath.Join(dir, "captions.ass"), []byte(ass), 0o600); err != nil {
			return err
		}
		t1 := time.Now()
		if err := w.ffmpeg(ctx, dir, VideoArgs(total, "audio.m4a", "captions.ass", w.cfg.FontsDir, "video.mp4")); err != nil {
			return err
		}
		renderSeconds.WithLabelValues("video").Observe(time.Since(t1).Seconds())
		u, err := w.upload(ctx, dir, "video.mp4", "clips/"+c.ID+"/video.mp4", "video/mp4", "video")
		if err != nil {
			return err
		}
		videoURI = &u
	}
	return w.st.FinishClip(ctx, c.ID, audioURI, videoURI)
}

func (w *Worker) upload(ctx context.Context, dir, name, key, ctype, output string) (string, error) {
	p := filepath.Join(dir, name)
	if fi, err := os.Stat(p); err == nil {
		clipBytes.WithLabelValues(output).Add(float64(fi.Size()))
	}
	return w.obj.PutFile(ctx, key, p, ctype)
}

func (w *Worker) ffmpeg(ctx context.Context, dir string, args []string) error {
	ctx, cancel := context.WithTimeout(ctx, w.cfg.Lease/2)
	defer cancel()
	cmd := exec.CommandContext(ctx, w.cfg.FFmpeg, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if len(msg) > 400 {
			msg = msg[len(msg)-400:]
		}
		return fmt.Errorf("ffmpeg: %w: %s", err, msg)
	}
	return nil
}
