// Package app wires the notifier: the fan-out (events.confirmed), sender (push.requests) and
// trial-reminder (entitlement.changes + leader-drained scheduled_push) stages selected by
// NOTIFIER_ROLES, and the ops listener (/metrics, /healthz, /readyz).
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

	"github.com/squelch/squelch/services/notifier/internal/bus"
	"github.com/squelch/squelch/services/notifier/internal/config"
	"github.com/squelch/squelch/services/notifier/internal/fanout"
	"github.com/squelch/squelch/services/notifier/internal/metrics"
	"github.com/squelch/squelch/services/notifier/internal/push"
	"github.com/squelch/squelch/services/notifier/internal/sender"
	"github.com/squelch/squelch/services/notifier/internal/store"
	"github.com/squelch/squelch/services/notifier/internal/trial"
)

// Addrs are the bound listener addresses.
type Addrs struct{ Ops string }

// Providers builds the APNs and FCM providers, falling back to dry-run loggers when credentials
// are absent (local development) or PUSH_DRY_RUN is set.
func Providers(cfg *config.Config, log *slog.Logger) (map[string]push.Provider, error) {
	out := map[string]push.Provider{
		"ios":     &push.Logger{Platform: "ios", Log: log.With("component", "push-dry-run")},
		"android": &push.Logger{Platform: "android", Log: log.With("component", "push-dry-run")},
	}
	if cfg.DryRun {
		log.Warn("PUSH_DRY_RUN=true: pushes are logged, not sent")
		return out, nil
	}
	hc := push.HTTPClient()
	if cfg.APNsConfigured() {
		a, err := push.NewAPNs(cfg.APNsURL(), cfg.APNsTopic, cfg.APNsKeyID, cfg.APNsTeamID, cfg.APNsKey, hc)
		if err != nil {
			return nil, err
		}
		out["ios"] = a
	} else {
		log.Warn("APNs credentials absent: iOS pushes are logged (dry run)")
	}
	if cfg.FCMConfigured() {
		f, err := push.NewFCM(cfg.FCMBaseURL, cfg.FCMTokenURL, cfg.FCMServiceAccount, hc)
		if err != nil {
			return nil, err
		}
		out["android"] = f
	} else {
		log.Warn("FCM service account absent: Android pushes are logged (dry run)")
	}
	return out, nil
}

// Run starts the configured roles and blocks until ctx ends or the ops listener fails.
func Run(ctx context.Context, cfg *config.Config, log *slog.Logger, version string, started func(Addrs)) error {
	startCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	pg, err := store.Open(startCtx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("postgres: %w", err)
	}
	defer pg.Close()
	prod, err := bus.NewProducer(cfg.Brokers)
	if err != nil {
		return fmt.Errorf("kafka producer: %w", err)
	}
	defer prod.Close()

	checks := map[string]func(context.Context) error{"postgres": pg.Ping, "kafka": prod.Ping}
	var consumers []*bus.Consumer
	defer func() {
		for _, c := range consumers {
			c.Close()
		}
	}()
	consume := func(role, topic string, conc int, h bus.Handler) error {
		c, err := bus.NewConsumer(bus.ConsumerConfig{Brokers: cfg.Brokers, Group: cfg.Group(role), Topic: topic,
			FromStart: cfg.FromStart, Concurrency: conc, Handle: h, Log: log.With("component", role)})
		if err != nil {
			return fmt.Errorf("kafka %s: %w", role, err)
		}
		consumers = append(consumers, c)
		return nil
	}

	var reminders *trial.Reminders
	if cfg.Has(config.RoleFanout) {
		f := &fanout.Fanout{Store: pg, Producer: prod, PushTopic: cfg.PushTopic, Scheme: cfg.DeepLinkScheme,
			MaxEventAge: cfg.MaxEventAge, DefaultCap: cfg.DefaultDailyCap, Log: log.With("component", "fanout")}
		if err := consume(config.RoleFanout, cfg.EventsTopic, 4, f.Handle); err != nil {
			return err
		}
	}
	if cfg.Has(config.RoleSender) {
		providers, err := Providers(cfg, log)
		if err != nil {
			return err
		}
		s := &sender.Sender{Store: pg, Providers: providers, MaxPushAge: cfg.MaxPushAge,
			Limiter: sender.NewLimiter(cfg.SendRate), Log: log.With("component", "sender")}
		if err := consume(config.RoleSender, cfg.PushTopic, cfg.SendConcurrency, s.Handle); err != nil {
			return err
		}
	}
	if cfg.Has(config.RoleTrial) {
		reminders = &trial.Reminders{Store: pg, Producer: prod, PushTopic: cfg.PushTopic, AppName: cfg.AppName,
			Scheme: cfg.DeepLinkScheme, Log: log.With("component", "trial")}
		if err := consume(config.RoleTrial, cfg.EntitlementsTopic, 4, reminders.Handle); err != nil {
			return err
		}
	}

	ops := http.NewServeMux()
	ops.Handle("GET /metrics", metrics.Handler())
	ops.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	ops.HandleFunc("GET /readyz", readyz(checks))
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
	for _, c := range consumers {
		bg.Go(func() { c.Run(runCtx) })
	}
	if reminders != nil {
		bg.Go(func() { leaderLoop(runCtx, cfg, pg, reminders, log.With("component", "scheduler")) })
	}

	log.Info("started", "version", version, "ops", ln.Addr().String(), "roles", cfg.Roles,
		"apns", cfg.APNsConfigured() && !cfg.DryRun, "fcm", cfg.FCMConfigured() && !cfg.DryRun)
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
	bg.Wait()
	shutdown, cancelShutdown := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelShutdown()
	_ = hs.Shutdown(shutdown)
	return runErr
}

// leaderLoop drains scheduled_push every SchedulerEvery on exactly one instance (advisory lock)
// and trims bookkeeping hourly.
func leaderLoop(ctx context.Context, cfg *config.Config, pg *store.PG, r *trial.Reminders, log *slog.Logger) {
	for {
		release, lost, ok, err := pg.TryLock(ctx, store.LockScheduler)
		if err != nil && ctx.Err() == nil {
			log.Warn("scheduler lock error", "err", err)
		}
		if ok {
			metrics.SchedulerLeader.Set(1)
			log.Info("scheduler leader", "every", cfg.SchedulerEvery.String())
			lead(ctx, cfg, pg, r, lost, log)
			release()
			metrics.SchedulerLeader.Set(0)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(30 * time.Second):
		}
	}
}

func lead(ctx context.Context, cfg *config.Config, pg *store.PG, r *trial.Reminders, lost <-chan struct{}, log *slog.Logger) {
	tick := time.NewTicker(cfg.SchedulerEvery)
	defer tick.Stop()
	var lastCleanup time.Time
	for {
		if err := r.Drain(ctx); err != nil && ctx.Err() == nil {
			log.Warn("drain failed; retried next tick", "err", err)
		}
		if time.Since(lastCleanup) > time.Hour {
			if n, err := pg.Cleanup(ctx); err != nil && ctx.Err() == nil {
				log.Warn("cleanup failed", "err", err)
			} else if n > 0 {
				log.Info("cleanup", "rows", n)
			}
			lastCleanup = time.Now()
		}
		select {
		case <-ctx.Done():
			return
		case <-lost:
			log.Warn("scheduler lock lost")
			return
		case <-tick.C:
		}
	}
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
