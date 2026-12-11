// Package app wires the API: public listener (REST under /v1) and ops listener (/metrics,
// /healthz, /readyz), plus the outbox drain and the daily RevenueCat reconcile.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/redis/go-redis/v9"
	"github.com/twmb/franz-go/pkg/kgo"

	contracts "github.com/squelch/squelch/packages/contracts/go"
	"github.com/squelch/squelch/packages/edgekit/urlsign"
	"github.com/squelch/squelch/services/api/internal/auth"
	"github.com/squelch/squelch/services/api/internal/config"
	"github.com/squelch/squelch/services/api/internal/entitlements"
	"github.com/squelch/squelch/services/api/internal/httpapi"
	"github.com/squelch/squelch/services/api/internal/positions"
	"github.com/squelch/squelch/services/api/internal/ratelimit"
	"github.com/squelch/squelch/services/api/internal/store"
	"github.com/squelch/squelch/services/api/internal/telemetry"
	"github.com/squelch/squelch/services/api/internal/ws"
)

// Addrs are the bound listener addresses.
type Addrs struct{ API, Ops string }

// kafkaProducer adapts franz-go to entitlements.Producer.
type kafkaProducer struct{ cl *kgo.Client }

func (k kafkaProducer) Produce(ctx context.Context, topic, key string, value []byte) error {
	return k.cl.ProduceSync(ctx, &kgo.Record{Topic: topic, Key: []byte(key), Value: value}).FirstErr()
}

// Run starts the API and blocks until ctx ends or a listener fails.
func Run(ctx context.Context, cfg *config.Config, log *slog.Logger, version string, started func(Addrs)) error {
	shutdownTracing, err := telemetry.InitTracing(ctx, "squelch-api", version)
	if err != nil {
		return fmt.Errorf("tracing: %w", err)
	}
	defer func() { _ = shutdownTracing(context.Background()) }()

	startCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	pg, err := store.Open(startCtx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("postgres: %w", err)
	}
	defer pg.Close()
	ropt, err := redis.ParseURL(cfg.RedisURL)
	if err != nil {
		return fmt.Errorf("REDIS_URL: %w", err)
	}
	rdb := redis.NewClient(ropt)
	defer func() { _ = rdb.Close() }()

	signer, err := urlsign.New(cfg.URLKeyCurrent, cfg.URLKeyPrevious)
	if err != nil {
		return fmt.Errorf("url signing: %w", err)
	}
	s3, err := presigner(cfg)
	if err != nil {
		return fmt.Errorf("s3: %w", err)
	}

	ent := entitlements.New(pg.Pool, entitlements.Config{
		WebhookSecret: cfg.RevenueCatWebhookSecret, APIKey: cfg.RevenueCatAPIKey,
		APIBase: cfg.RevenueCatAPIBase, ReconcileEvery: cfg.ReconcileEvery,
	}, log.With("component", "entitlements"))
	telemetry.Registry.MustRegister(entitlements.Metrics()...)

	var kafka *kgo.Client
	if len(cfg.Brokers) > 0 {
		if kafka, err = kgo.NewClient(kgo.SeedBrokers(cfg.Brokers...), kgo.AllowAutoTopicCreation(),
			kgo.ProducerBatchCompression(kgo.NoCompression())); err != nil {
			return fmt.Errorf("kafka: %w", err)
		}
		defer kafka.Close()
	} else {
		log.Warn("KAFKA_BROKERS not set: outbox rows (entitlement.changes) stay queued in Postgres")
	}

	// Positions (WP7): buffer fed from positions.fused, block list loaded before serving
	// (the buffer fails closed until then), WebSocket hub fanning out at 1 Hz.
	telemetry.Registry.MustRegister(positions.Metrics()...)
	telemetry.Registry.MustRegister(ws.Metrics()...)
	keep := cfg.WSFreeDelay + positions.DefaultStale + 10*time.Second
	buf := positions.NewBuffer(positions.Options{Keep: keep})
	if err := positions.LoadBlocked(startCtx, buf, pg.BlockedICAO); err != nil {
		return fmt.Errorf("block list: %w", err)
	}
	tokens := auth.NewTokens(cfg.JWTKey, cfg.JWTKeyPrevious, cfg.AccessTTL)
	lv := newLive(cfg, log, pg, rdb, kafka, buf.Blocked) // WP10/WP11 (live.go)
	hub := ws.New(ws.Config{Policy: ws.Policy{FreeDelay: cfg.WSFreeDelay, HomeRadiusNM: cfg.WSHomeRadiusNM},
		LiveQueue: cfg.WSLiveQueue, ShedCaptionsConns: cfg.WSShedCaptionsConns, ShedPositionsConns: cfg.WSShedPositionsConns,
		Follow: lv.engine, FreeFollow: lv.freeGate, Listeners: lv.listeners},
		tokens, pg, buf, log)
	var posSource positions.Source
	if len(cfg.Brokers) > 0 {
		posSource = positions.KafkaSource{Brokers: cfg.Brokers, Prefill: keep, Log: log.With("component", "positions")}
	} else {
		log.Warn("KAFKA_BROKERS not set: WebSocket positions stay empty")
	}

	reconcile := ent.ReconcileUser
	if cfg.RevenueCatAPIKey == "" {
		reconcile = nil
	}
	api := httpapi.New(httpapi.Deps{
		Store: pg, Tokens: tokens, WS: hub,
		Identity: auth.NewVerifier(auth.Apple(cfg.AppleClientIDs), auth.Google(cfg.GoogleClientIDs)),
		Limiter:  ratelimit.New(rdb, time.Minute), Signer: signer, RelayURL: cfg.RelayURL,
		S3: s3, S3Bucket: cfg.S3Bucket, AudioTTL: cfg.AudioURLTTL,
		Webhook: ent.WebhookHandler(), Reconcile: reconcile, RefreshTTL: cfg.RefreshTTL,
		CountryHeader: cfg.CountryHeader, ClientIPHeader: cfg.ClientIPHeader,
		RateLimit: cfg.RateLimit, SessionLimit: cfg.SessionLimit, Log: log,
		Admin: lv.admin, Redis: rdb, Follow: lv.engine, FreeFollow: lv.freeGate, HomeCacheTTL: cfg.HomeFeedCacheTTL,
	})

	ops := http.NewServeMux()
	ops.Handle("GET /metrics", telemetry.Handler())
	ops.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	ops.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		c, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		err := errors.Join(pg.Ping(c), rdb.Ping(c).Err())
		if err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte("ready\n"))
	})

	servers := []*http.Server{
		{Addr: cfg.Addr, Handler: api.Handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 2 * time.Minute},
		{Addr: cfg.MetricsAddr, Handler: ops, ReadHeaderTimeout: 10 * time.Second},
	}
	errc := make(chan error, len(servers))
	var bound []string
	for i, hs := range servers {
		ln, err := net.Listen("tcp", hs.Addr)
		if err != nil {
			return fmt.Errorf("listen %s: %w", hs.Addr, err)
		}
		bound = append(bound, ln.Addr().String())
		log.Info("listening", "addr", ln.Addr().String(), "role", []string{"api", "ops"}[i])
		go func() {
			if err := hs.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errc <- err
			}
		}()
	}

	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()
	var bg sync.WaitGroup
	if kafka != nil {
		bg.Go(func() { entitlements.RunOutbox(runCtx, pg.Pool, kafkaProducer{kafka}, log.With("component", "outbox")) })
	}
	bg.Go(func() { ent.RunReconcile(runCtx) })
	bg.Go(func() { hub.Run(runCtx) })
	lv.start(runCtx, &bg, hub, api)
	bg.Go(func() { positions.RunPruner(runCtx, buf) })
	bg.Go(func() {
		positions.RunBlocklist(runCtx, buf, pg.BlockedICAO, cfg.BlocklistEvery, log.With("component", "positions"))
	})
	if posSource != nil {
		bg.Go(func() {
			sink := func(m contracts.TopicPositionFused) { buf.Ingest(m); lv.engine.Position(m) }
			if err := posSource.Run(runCtx, sink); err != nil {
				log.Error("positions consumer stopped", "component", "positions", "err", err)
			}
		})
	}
	log.Info("started", "version", version)
	if started != nil {
		started(Addrs{API: bound[0], Ops: bound[1]})
	}

	var runErr error
	select {
	case <-ctx.Done():
	case runErr = <-errc:
	}
	log.Info("shutting down")
	cancelRun() // also closes WebSocket connections (hijacked: http.Server.Shutdown does not track them)
	sctx, scancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer scancel()
	for _, hs := range servers {
		_ = hs.Shutdown(sctx)
	}
	bg.Wait()
	return runErr
}

// presigner signs audio URLs for the host clients use (S3_PUBLIC_ENDPOINT). Presigning is
// local computation; this client never needs to reach that host.
func presigner(cfg *config.Config) (*minio.Client, error) {
	u := cfg.S3PublicEndpoint
	secure := false
	if h, ok := cutScheme(u, "https://"); ok {
		u, secure = h, true
	} else if h, ok := cutScheme(u, "http://"); ok {
		u = h
	}
	return minio.New(u, &minio.Options{Creds: credentials.NewStaticV4(cfg.S3AccessKey, cfg.S3SecretKey, ""), Secure: secure, Region: cfg.S3Region})
}

func cutScheme(s, p string) (string, bool) {
	if len(s) >= len(p) && s[:len(p)] == p {
		return s[len(p):], true
	}
	return s, false
}
