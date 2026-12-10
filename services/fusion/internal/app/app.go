// Package app wires fusion: the positions.raw consumer and 1 Hz pipeline, the adsb.lol poller
// (one leader across instances), the block-list refresher with history purge, the nightly LADD
// import and the ops listener (/metrics, /healthz, /readyz).
package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/squelch/squelch/services/fusion/internal/adsblol"
	"github.com/squelch/squelch/services/fusion/internal/blocklist"
	"github.com/squelch/squelch/services/fusion/internal/config"
	"github.com/squelch/squelch/services/fusion/internal/metrics"
	"github.com/squelch/squelch/services/fusion/internal/pipeline"
	"github.com/squelch/squelch/services/fusion/internal/store"
	"github.com/squelch/squelch/services/fusion/internal/track"
)

// Addrs are the bound listener addresses.
type Addrs struct{ Ops string }

// Run starts fusion and blocks until ctx ends or the ops listener fails.
func Run(ctx context.Context, cfg *config.Config, log *slog.Logger, version string, started func(Addrs)) error {
	startCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	pg, err := store.Open(startCtx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("postgres: %w", err)
	}
	defer pg.Close()

	// The block list must be in memory before the first fix is read: never process without it.
	bl := &blocklist.List{}
	added, err := refreshBlocklist(startCtx, pg, bl)
	if err != nil {
		return fmt.Errorf("block list: %w", err)
	}
	airports, err := pg.Airports(startCtx)
	if err != nil {
		return fmt.Errorf("airports: %w", err)
	}

	k, err := pipeline.NewKafka(pipeline.KafkaConfig{Brokers: cfg.Brokers, Group: cfg.Group,
		RawTopic: cfg.RawTopic, FusedTopic: cfg.FusedTopic, FromStart: cfg.FromStart})
	if err != nil {
		return fmt.Errorf("kafka: %w", err)
	}
	defer k.Close()

	tr := track.New(airports)
	tr.StaleAfter = cfg.StaleAfter
	pl := pipeline.New(tr, pg, k, bl, log)
	k.SetOnRevoke(func(c context.Context) {
		if pl.Tick(c) {
			if err := k.Commit(c); err != nil {
				log.Warn("commit on revoke failed", "err", err)
			}
		}
	})

	ops := http.NewServeMux()
	ops.Handle("GET /metrics", metrics.Handler())
	ops.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	ops.HandleFunc("GET /readyz", readyz(map[string]func(context.Context) error{
		"postgres":  pg.Ping,
		"kafka":     k.Ping,
		"blocklist": func(context.Context) error { return boolErr(bl.Loaded(), "not loaded") },
	}))
	hs := &http.Server{Addr: cfg.MetricsAddr, Handler: ops, ReadHeaderTimeout: 10 * time.Second}
	ln, err := net.Listen("tcp", cfg.MetricsAddr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", cfg.MetricsAddr, err)
	}
	errc := make(chan error, 1)
	go func() {
		if err := hs.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errc <- err
		}
	}()

	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()
	var bg sync.WaitGroup
	bg.Go(func() { purge(runCtx, pg, added, log) }) // history of everything blocked, idempotent
	bg.Go(func() { _ = pl.Run(runCtx, k) })
	bg.Go(func() {
		every(runCtx, cfg.BlocklistRefresh, func() {
			added, err := refreshBlocklist(runCtx, pg, bl)
			if err != nil {
				log.Error("block list refresh failed; keeping the previous list", "err", err)
				return
			}
			if len(added) > 0 {
				pl.Purge(added)
				purge(runCtx, pg, added, log)
			}
		})
	})
	bg.Go(func() {
		every(runCtx, time.Hour, func() {
			if a, err := pg.Airports(runCtx); err == nil {
				pl.SetAirports(a)
			}
		})
	})
	bg.Go(func() { nightlyLADD(runCtx, cfg, pg, bl, pl, log) })
	if len(cfg.ADSBLolAreas) > 0 {
		poller := &adsblol.Poller{
			Client:   &adsblol.Client{Base: cfg.ADSBLolBase, Key: cfg.ADSBLolKey, HTTP: &http.Client{Timeout: 15 * time.Second}},
			Areas:    cfg.ADSBLolAreas,
			Interval: cfg.PollInterval(),
			Breaker:  adsblol.NewBreaker(3, cfg.BreakerCooldown, 10*time.Minute),
			Blocked:  bl.Blocked,
			Publish:  k.PublishRaw,
			Log:      log.With("component", "adsblol"),
		}
		bg.Go(func() { leaderLoop(runCtx, pg, poller, log) })
	} else {
		log.Info("adsb.lol polling off (ADSBLOL_AREAS empty); own receivers only")
	}

	log.Info("started", "version", version, "ops", ln.Addr().String(), "blocked", bl.Len(),
		"airports", len(airports), "adsblol_areas", len(cfg.ADSBLolAreas), "poll_every", cfg.PollInterval().String())
	if started != nil {
		started(Addrs{Ops: ln.Addr().String()})
	}

	var runErr error
	select {
	case <-ctx.Done():
	case runErr = <-errc:
	}
	log.Info("shutting down")
	cancelRun()
	bg.Wait() // the pipeline flushes and commits on the way out
	shutdown, cancelShutdown := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelShutdown()
	_ = hs.Shutdown(shutdown)
	return runErr
}

func refreshBlocklist(ctx context.Context, pg *store.PG, bl *blocklist.List) ([]string, error) {
	icao, reg, err := pg.BlockList(ctx)
	if err != nil {
		metrics.BlocklistRefresh.WithLabelValues("error").Inc()
		return nil, err
	}
	added := bl.Replace(icao, reg)
	metrics.BlocklistRefresh.WithLabelValues("ok").Inc()
	metrics.BlocklistSize.Set(float64(bl.Len()))
	return added, nil
}

func purge(ctx context.Context, pg *store.PG, icao []string, log *slog.Logger) {
	if len(icao) == 0 {
		return
	}
	n, err := pg.PurgePositions(ctx, icao)
	metrics.BlockedPurged.Add(float64(n))
	if err != nil {
		log.Error("purging positions of blocked aircraft failed; retried on next change or restart", "err", err)
		return
	}
	if n > 0 {
		log.Info("purged stored positions of blocked aircraft", "aircraft", len(icao), "rows", n)
	}
}

func nightlyLADD(ctx context.Context, cfg *config.Config, pg *store.PG, bl *blocklist.List, pl *pipeline.Pipeline, log *slog.Logger) {
	for {
		next := blocklist.NextRun(time.Now(), cfg.LADDHour, cfg.LADDMinute)
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Until(next)):
		}
		if cfg.LADDSource == "" {
			metrics.LADDImports.WithLabelValues("skipped").Inc()
			log.Warn("LADD_SOURCE not set; nightly LADD import skipped")
			continue
		}
		if err := importLADD(ctx, cfg.LADDSource, pg, log); err != nil {
			continue
		}
		if added, err := refreshBlocklist(ctx, pg, bl); err == nil && len(added) > 0 {
			pl.Purge(added)
			purge(ctx, pg, added, log)
		}
	}
}

func importLADD(ctx context.Context, src string, pg *store.PG, log *slog.Logger) error {
	rc, err := blocklist.Fetch(ctx, src)
	if err != nil {
		metrics.LADDImports.WithLabelValues("error").Inc()
		log.Error("LADD download failed; keeping the current list", "err", err)
		return err
	}
	entries, invalid, err := blocklist.ParseLADD(rc)
	_ = rc.Close()
	if err != nil {
		metrics.LADDImports.WithLabelValues("error").Inc()
		log.Error("LADD parse failed; keeping the current list", "err", err)
		return err
	}
	added, removed, err := pg.ImportLADD(ctx, entries, 0.9)
	switch {
	case errors.Is(err, store.ErrShrink):
		metrics.LADDImports.WithLabelValues("refused_shrink").Inc()
		log.Error("LADD import refused; keeping the current list", "err", err)
		return err
	case err != nil:
		metrics.LADDImports.WithLabelValues("error").Inc()
		log.Error("LADD import failed; keeping the current list", "err", err)
		return err
	}
	metrics.LADDImports.WithLabelValues("ok").Inc()
	log.Info("LADD imported", "entries", len(entries), "invalid_lines", invalid, "added", added, "removed", removed)
	return nil
}

// leaderLoop runs the adsb.lol poller on exactly one instance (Postgres advisory lock).
func leaderLoop(ctx context.Context, pg *store.PG, p *adsblol.Poller, log *slog.Logger) {
	for {
		release, lost, ok, err := pg.TryLock(ctx, store.LockADSBLolPoller)
		if err != nil && ctx.Err() == nil {
			log.Warn("adsb.lol leader lock error", "err", err)
		}
		if ok {
			metrics.ADSBLolLeader.Set(1)
			log.Info("adsb.lol poller leader", "areas", len(p.Areas), "every", p.Interval.String())
			pctx, cancel := context.WithCancel(ctx)
			go func() {
				select {
				case <-lost:
					log.Warn("adsb.lol leader lock lost")
					cancel()
				case <-pctx.Done():
				}
			}()
			p.Run(pctx)
			cancel()
			release()
			metrics.ADSBLolLeader.Set(0)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(30 * time.Second):
		}
	}
}

func every(ctx context.Context, d time.Duration, f func()) {
	t := time.NewTicker(d)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			f()
		}
	}
}

func boolErr(ok bool, msg string) error {
	if ok {
		return nil
	}
	return errors.New(msg)
}

func readyz(checks map[string]func(context.Context) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		res, ok := map[string]string{}, true
		for name, check := range checks {
			if err := check(ctx); err != nil {
				res[name], ok = err.Error(), false
			} else {
				res[name] = "ok"
			}
		}
		w.Header().Set("Content-Type", "application/json")
		if !ok {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		_ = json.NewEncoder(w).Encode(res)
	}
}
