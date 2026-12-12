// Command relay is the Squelch live relay: it reads each live feed's frames straight from its
// ingest owner, packages them as LL-HLS (Opus + AAC-LC fallback, rt + d60 renditions) and
// serves them through signed URLs to the CDN (contracts/relay.md).
package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/redis/go-redis/v9"
	"github.com/squelch/squelch/packages/edgekit/urlsign"
	"github.com/squelch/squelch/services/relay/internal/aacenc"
	"github.com/squelch/squelch/services/relay/internal/config"
	"github.com/squelch/squelch/services/relay/internal/feedset"
	"github.com/squelch/squelch/services/relay/internal/metrics"
	"github.com/squelch/squelch/services/relay/internal/origin"
	"github.com/squelch/squelch/services/relay/internal/packager"
	"github.com/squelch/squelch/services/relay/internal/upstream"
)

type wallClock struct{}

func (wallClock) Now() time.Time { return time.Now() }

func main() {
	cfg, err := config.FromEnv()
	if err != nil {
		slog.Error("config", "component", "relay", "err", err)
		os.Exit(2)
	}
	var lvl slog.Level
	if err := lvl.UnmarshalText([]byte(cfg.LogLevel)); err != nil {
		lvl = slog.LevelInfo
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: lvl}))
	slog.SetDefault(log)
	if err := run(cfg, log); err != nil {
		log.Error("relay stopped", "component", "relay", "err", err)
		os.Exit(1)
	}
}

func run(cfg *config.Config, log *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	signer, err := urlsign.New(cfg.SigningCurrent, cfg.SigningPrevious)
	if err != nil {
		return err
	}
	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	ropt, err := redis.ParseURL(cfg.RedisURL)
	if err != nil {
		return err
	}
	rdb := redis.NewClient(ropt)
	defer func() { _ = rdb.Close() }()

	m := metrics.New()
	shared, err := packager.NewShared()
	if err != nil {
		return err
	}
	ffmpeg, err := aacenc.Lookup(cfg.FFmpeg)
	if err != nil {
		// Opus keeps working; aac.m3u8 answers 503 until ffmpeg is available.
		log.Warn("AAC fallback disabled", "component", "relay", "err", err)
	}

	upClient := &http.Client{Transport: &http.Transport{
		DialContext:           (&net.Dialer{Timeout: 2 * time.Second, KeepAlive: 15 * time.Second}).DialContext,
		ResponseHeaderTimeout: 3 * time.Second,
		MaxIdleConnsPerHost:   64,
		IdleConnTimeout:       90 * time.Second,
	}} // no overall Timeout: the live body is endless

	feeds := &feedset.Manager{
		Source:   feedset.PG{Pool: pool},
		Upstream: upstream.LeaseSource{Leases: upstream.RedisLeases{Client: rdb}, Client: upClient, Token: cfg.InternalToken},
		Packager: packager.Config{JitterMs: cfg.JitterMs, Retention: cfg.Retention, FFmpeg: ffmpeg},
		Shared:   shared,
		Clock:    wallClock{},
		Metrics:  m,
		Log:      log,
	}
	org := &origin.Origin{
		Feeds: feeds, Signer: signer, Now: time.Now, Metrics: m, Log: log,
		BlockTimeout: origin.DefaultBlockTimeout, JitterMs: cfg.JitterMs,
	}

	ready := func(r *http.Request) bool {
		if !feeds.Ready() {
			return false
		}
		pctx, cancel := context.WithTimeout(r.Context(), time.Second)
		defer cancel()
		return rdb.Ping(pctx).Err() == nil
	}
	health := func(mux *http.ServeMux) {
		mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
		mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
			if !ready(r) {
				http.Error(w, "not ready", http.StatusServiceUnavailable)
				return
			}
			_, _ = w.Write([]byte("ready\n"))
		})
	}

	pub := http.NewServeMux()
	pub.Handle("/v1/live/", org.Handler())
	health(pub)
	opsMux := http.NewServeMux()
	opsMux.Handle("GET /metrics", promhttp.HandlerFor(m.Registry, promhttp.HandlerOpts{}))
	health(opsMux)

	servers := []*http.Server{
		// WriteTimeout covers the longest blocking reload (6 s) with room to send the body.
		{Addr: cfg.Addr, Handler: pub, ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 20 * time.Second, IdleTimeout: 120 * time.Second},
		{Addr: cfg.MetricsAddr, Handler: opsMux, ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 30 * time.Second},
	}
	errc := make(chan error, len(servers))
	for _, s := range servers {
		go func() {
			log.Info("listening", "component", "relay", "addr", s.Addr)
			if err := s.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errc <- err
			}
		}()
	}
	feedsDone := make(chan struct{})
	go func() { defer close(feedsDone); feeds.Run(ctx, cfg.FeedRefresh) }()

	var runErr error
	select {
	case <-ctx.Done():
	case runErr = <-errc:
		stop()
	}
	log.Info("shutting down", "component", "relay")
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, s := range servers {
		_ = s.Shutdown(sctx)
	}
	<-feedsDone
	return runErr
}
