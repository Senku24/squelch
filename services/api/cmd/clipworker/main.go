// Command clipworker renders pending clips (POST /v1/clips) with ffmpeg: mixed audio (m4a)
// and, for premium requests, a captioned square video (mp4). It runs beside the API in its
// own image (ffmpeg + fonts); several replicas share the queue via SKIP LOCKED leases.
// It serves /metrics, /healthz and /readyz on CLIP_WORKER_METRICS_ADDR.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"github.com/squelch/squelch/services/api/internal/app"
	"github.com/squelch/squelch/services/api/internal/clipworker"
	"github.com/squelch/squelch/services/api/internal/config"
	"github.com/squelch/squelch/services/api/internal/objstore"
	"github.com/squelch/squelch/services/api/internal/store"
	"github.com/squelch/squelch/services/api/internal/telemetry"
)

func main() {
	once := flag.Bool("once", false, "render at most one pending clip and exit")
	flag.Parse()
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil)).With("component", "clipworker")
	if err := run(log, *once); err != nil {
		log.Error("stopped", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger, once bool) error {
	cfg, err := config.LoadJob(os.Getenv)
	if err != nil {
		return err
	}
	if cfg.S3Endpoint == "" || cfg.S3Bucket == "" {
		return errors.New("S3_ENDPOINT and S3_BUCKET are required")
	}
	wc := app.ClipWorkerConfig(cfg)
	if _, err := exec.LookPath(cfg.Replay.FFmpeg); err != nil {
		return fmt.Errorf("ffmpeg: %w", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	st, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer st.Close()
	obj, err := objstore.New(cfg.S3Endpoint, cfg.S3AccessKey, cfg.S3SecretKey, cfg.S3Bucket, cfg.S3Region)
	if err != nil {
		return err
	}
	w := clipworker.New(st, obj, wc, log)
	if once {
		did, err := w.Once(ctx)
		log.Info("once", "rendered", did)
		return err
	}
	telemetry.Registry.MustRegister(clipworker.Metrics()...)
	addr := os.Getenv("CLIP_WORKER_METRICS_ADDR")
	if addr == "" {
		addr = ":9118"
	}
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", telemetry.Handler())
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("GET /readyz", func(rw http.ResponseWriter, r *http.Request) {
		c, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := st.Pool.Ping(c); err != nil {
			http.Error(rw, "db", http.StatusServiceUnavailable)
			return
		}
		if err := obj.Ping(c); err != nil {
			http.Error(rw, "s3", http.StatusServiceUnavailable)
			return
		}
		rw.WriteHeader(http.StatusNoContent)
	})
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("metrics listener", "err", err)
			stop()
		}
	}()
	log.Info("started", "metrics", addr, "concurrency", wc.Concurrency)
	w.Run(ctx)
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return srv.Shutdown(sctx)
}
