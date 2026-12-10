// Package app wires ingest's components and runs its three listeners: the mTLS edge
// listener (sessions and backfill uploads), the internal live-stream listener for the relay and
// the ops listener (/metrics, /healthz, /readyz).
package app

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/squelch/squelch/packages/edgekit/devpki"
	"github.com/squelch/squelch/packages/edgekit/opus"
	"github.com/squelch/squelch/services/ingest/internal/bus"
	"github.com/squelch/squelch/services/ingest/internal/config"
	"github.com/squelch/squelch/services/ingest/internal/health"
	"github.com/squelch/squelch/services/ingest/internal/hub"
	"github.com/squelch/squelch/services/ingest/internal/lease"
	"github.com/squelch/squelch/services/ingest/internal/metrics"
	"github.com/squelch/squelch/services/ingest/internal/objstore"
	"github.com/squelch/squelch/services/ingest/internal/segment"
	"github.com/squelch/squelch/services/ingest/internal/server"
	"github.com/squelch/squelch/services/ingest/internal/store"
	"github.com/squelch/squelch/services/ingest/internal/writer"
)

// Addrs are the bound listener addresses (useful when the config asks for port 0).
type Addrs struct{ Edge, Internal, Ops string }

// Run starts ingest and blocks until ctx ends or a listener fails, then shuts down gracefully:
// sessions store their open carriers and release their leases before the process exits.
// started, if not nil, is called once every listener is bound.
func Run(ctx context.Context, cfg *config.Config, log *slog.Logger, version string, started func(Addrs)) error {
	tlsCfg, err := edgeTLS(cfg)
	if err != nil {
		return fmt.Errorf("edge tls: %w", err)
	}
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

	kafka, err := bus.NewKafka(cfg.Brokers)
	if err != nil {
		return fmt.Errorf("kafka: %w", err)
	}
	defer kafka.Close()
	pub := bus.NewPublisher(kafka, 50_000, log)

	s3, err := objstore.NewS3(cfg.S3Endpoint, cfg.S3AccessKey, cfg.S3SecretKey, cfg.S3Bucket, cfg.S3Region)
	if err != nil {
		return fmt.Errorf("s3: %w", err)
	}

	leases := lease.NewRedis(rdb, cfg.InstanceID, cfg.LiveURL)
	newDecoder := func() (segment.Decoder, error) { return opus.NewDecoder() }
	w := writer.New(pg, s3, pub, newDecoder, log)

	tracker := health.New(healthEmitter(pg, pub, log), nil)
	tracker.OwnedElsewhere = func(feedID string) bool {
		c, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		v, ok, err := leases.Owner(c, feedID)
		return err == nil && ok && v.Instance != cfg.InstanceID
	}

	var srv *server.Server
	h := hub.New(cfg.InternalTok, func(id string) bool { return srv.Owns(id) }, log)
	srv = server.New(server.Config{
		Store: pg, Leases: leases, Writer: w, Hub: h, Health: tracker, Bus: pub,
		Uploads: server.RedisUploads{RDB: rdb}, PublicURL: cfg.PublicURL,
		UploadSecret: []byte(cfg.UploadSecret), AckInterval: cfg.AckInterval, Log: log,
	})

	internal := http.NewServeMux()
	internal.Handle("GET /internal/v1/feeds/{feed_id}/live", h)

	ops := http.NewServeMux()
	ops.Handle("GET /metrics", metrics.Handler())
	ops.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	ops.HandleFunc("GET /readyz", readyz(map[string]func(context.Context) error{
		"postgres": pg.Ping,
		"redis":    func(c context.Context) error { return rdb.Ping(c).Err() },
		"kafka":    kafka.Ping,
		"s3":       s3.Ping,
	}))

	servers := []*http.Server{
		{Addr: cfg.EdgeAddr, Handler: srv.Handler(), TLSConfig: tlsCfg, ReadHeaderTimeout: 10 * time.Second},
		{Addr: cfg.InternalAddr, Handler: internal, ReadHeaderTimeout: 10 * time.Second},
		{Addr: cfg.MetricsAddr, Handler: ops, ReadHeaderTimeout: 10 * time.Second},
	}
	errc := make(chan error, len(servers))
	var bound []string
	for i, hs := range servers {
		ln, err := net.Listen("tcp", hs.Addr)
		if err != nil {
			return fmt.Errorf("listen %s: %w", hs.Addr, err)
		}
		if i == 0 {
			ln = tls.NewListener(ln, tlsCfg)
		}
		bound = append(bound, ln.Addr().String())
		log.Info("listening", "addr", ln.Addr().String(), "role", []string{"edge", "internal", "ops"}[i])
		go func() {
			if err := hs.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errc <- err
			}
		}()
	}

	var bg sync.WaitGroup
	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()
	bg.Go(func() { srv.Run(runCtx) })
	bg.Go(func() {
		t := time.NewTicker(5 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-t.C:
				tracker.Tick()
				for feed, age := range tracker.PacketAges() {
					metrics.LastPacketAge.WithLabelValues(feed).Set(age.Seconds())
				}
				metrics.BusBacklog.Set(float64(pub.Backlog()))
				metrics.BusDropped.Add(float64(pub.Dropped.Swap(0)))
			}
		}
	})
	log.Info("started", "version", version, "instance", cfg.InstanceID, "opus", opus.Version())
	if started != nil {
		started(Addrs{Edge: bound[0], Internal: bound[1], Ops: bound[2]})
	}

	var runErr error
	select {
	case <-ctx.Done():
	case runErr = <-errc:
	}
	log.Info("shutting down")
	cancelRun()
	// Close the edge listener first so sessions flush their carriers and release leases.
	shutdown, cancelShutdown := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancelShutdown()
	for _, hs := range servers {
		_ = hs.Shutdown(shutdown)
	}
	srv.Wait()
	w.Close(15 * time.Second)
	pub.Close(5 * time.Second)
	bg.Wait()
	return runErr
}

// healthEmitter upserts feed_status and publishes feed.health. A failed upsert is logged; the
// tracker republishes live/degraded every 30 s, and offline is re-derived on the next session.
func healthEmitter(st store.Store, pub *bus.Publisher, log *slog.Logger) func(store.FeedStatus) {
	states := []string{"live", "degraded", "offline"}
	return func(s store.FeedStatus) {
		for _, name := range states {
			v := 0.0
			if name == s.State {
				v = 1
			}
			metrics.FeedState.WithLabelValues(s.FeedID, name).Set(v)
		}
		if s.SquelchDuty != nil {
			metrics.SquelchDuty.WithLabelValues(s.FeedID).Set(*s.SquelchDuty)
		}
		if s.SNRDB != nil {
			metrics.SNR.WithLabelValues(s.FeedID).Set(*s.SNRDB)
		}
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := st.UpsertFeedStatus(c, s); err != nil {
			log.Error("feed_status upsert failed", "feed", s.FeedID, "state", s.State, "err", err)
		}
		m, err := bus.JSON(bus.TopicFeedHealth, s.FeedID, "", health.NewPayload(s))
		if err == nil {
			pub.Publish(m)
		}
		log.Info("feed state", "feed", s.FeedID, "state", s.State)
	}
}

func readyz(checks map[string]func(context.Context) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		var errs []error
		for name, check := range checks {
			if err := check(c); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", name, err))
			}
		}
		if err := errors.Join(errs...); err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte("ready\n"))
	}
}

// edgeTLS requires a client certificate signed by the receiver CA (TLS 1.3).
func edgeTLS(cfg *config.Config) (*tls.Config, error) {
	if cfg.DevPKI {
		c := devpki.ServerTLS()
		c.ClientAuth = tls.RequireAndVerifyClientCert
		return c, nil
	}
	cert, err := tls.LoadX509KeyPair(cfg.TLSCert, cfg.TLSKey)
	if err != nil {
		return nil, err
	}
	caPEM, err := os.ReadFile(cfg.CACert)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return nil, errors.New("EDGE_CA_CERT: no certificates")
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		ClientCAs:    pool,
		ClientAuth:   tls.RequireAndVerifyClientCert,
	}, nil
}
