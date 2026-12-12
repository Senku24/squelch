package app

// WP10/WP11 wiring kept out of app.go: admin SSO verifier, the AutoSwitch engine with its Redis
// leader lease, and the topic fan-out that feeds the WebSocket hub and the engine.

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/twmb/franz-go/pkg/kgo"

	contracts "github.com/squelch/squelch/packages/contracts/go"
	"github.com/squelch/squelch/services/api/internal/auth"
	"github.com/squelch/squelch/services/api/internal/config"
	"github.com/squelch/squelch/services/api/internal/fanout"
	"github.com/squelch/squelch/services/api/internal/follow"
	"github.com/squelch/squelch/services/api/internal/httpapi"
	"github.com/squelch/squelch/services/api/internal/store"
	"github.com/squelch/squelch/services/api/internal/telemetry"
	"github.com/squelch/squelch/services/api/internal/ws"
)

// live holds the WP10/WP11 components.
type live struct {
	cfg     *config.Config
	log     *slog.Logger
	pg      *store.PG
	kafka   *kgo.Client
	replica string

	admin     *auth.AdminVerifier
	leader    *follow.Leader
	engine    *follow.Engine
	freeGate  follow.FreeGate
	listeners fanout.RedisListeners
}

func replicaID() string {
	h, _ := os.Hostname()
	if h == "" {
		h = "api"
	}
	return h + "-" + uuid.NewString()[:8]
}

func newLive(cfg *config.Config, log *slog.Logger, pg *store.PG, rdb *redis.Client, kafka *kgo.Client, blocked func(string) bool) *live {
	l := &live{cfg: cfg, log: log, pg: pg, kafka: kafka, replica: replicaID()}
	l.admin = auth.NewAdminVerifier(auth.AdminConfig{
		Issuer: cfg.AdminOIDCIssuer, Audience: cfg.AdminOIDCAudience, JWKSURL: cfg.AdminOIDCJWKSURL,
		RolesClaim: cfg.AdminRolesClaim, EmailDomain: cfg.AdminEmailDomain, EmailAllowlist: cfg.AdminEmailAllowlist,
		DevToken: cfg.AdminDevToken, Production: cfg.IsProduction(),
	})
	if !l.admin.Enabled() {
		log.Warn("admin sign-in not configured (ADMIN_OIDC_ISSUER or ADMIN_DEV_TOKEN): /v1/admin refuses every request")
	}
	l.leader = follow.NewLeader(rdb, l.replica)
	l.freeGate = follow.FreeGate{RDB: rdb, For: httpapi.FollowFreeSeconds * time.Second}
	l.listeners = fanout.RedisListeners{RDB: rdb, Replica: l.replica}
	l.engine = follow.NewEngine(follow.Config{
		Grace: cfg.FollowSwitchGrace, Hysteresis: cfg.FollowHysteresis, SpeechLock: cfg.FollowSpeechLock,
		HandoffWindow: cfg.FollowHandoffWindow, LostAfter: cfg.FollowLostAfter,
	}, l.leader, follow.RedisActive{RDB: rdb}, follow.RedisStates{RDB: rdb}, nil, blocked, log)
	telemetry.Registry.MustRegister(follow.Metrics()...)
	telemetry.Registry.MustRegister(fanout.Metrics()...)
	telemetry.Registry.MustRegister(httpapi.AdminMetrics()...)
	telemetry.Registry.MustRegister(httpapi.EventMetrics()...)
	return l
}

// sink publishes follow changes: to follow.changes when Kafka is configured (every replica's
// tailer then delivers them to its own followers), else straight to the local hub.
func (l *live) sink(hub *ws.Hub) follow.Sink {
	if l.kafka == nil {
		return func(_ context.Context, s contracts.FollowState) error { hub.Follow(s); return nil }
	}
	return func(ctx context.Context, s contracts.FollowState) error {
		b, err := json.Marshal(s)
		if err != nil {
			return err
		}
		c, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		return l.kafka.ProduceSync(c, &kgo.Record{Topic: contracts.TopicNameFollowChanges, Key: []byte(s.Icao24), Value: b}).FirstErr()
	}
}

// start runs the engine, leader lease, facility refresh, hub dispatcher and topic tailer.
func (l *live) start(ctx context.Context, bg *sync.WaitGroup, hub *ws.Hub, api *httpapi.Server) {
	l.engine.SetSink(l.sink(hub))
	if err := follow.LoadIndex(ctx, l.engine, l.pg.FollowData, l.log); err != nil {
		l.log.Warn("facility index not loaded yet; AutoSwitch predicts nothing until the next refresh", "component", "follow", "err", err)
	}
	bg.Go(func() { l.leader.Run(ctx) })
	bg.Go(func() { l.engine.Run(ctx) })
	bg.Go(func() { follow.RunIndex(ctx, l.engine, l.pg.FollowData, l.cfg.FollowFacilityRefresh, l.log) })
	bg.Go(func() { hub.RunLive(ctx) })
	bg.Go(func() { hub.RunMaintenance(ctx) })
	if len(l.cfg.Brokers) == 0 {
		l.log.Warn("KAFKA_BROKERS not set: no captions, highlights, events or follow changes reach WebSocket clients")
		return
	}
	router := &fanout.Router{
		TxClosed:       []func(contracts.TopicTransmissionClosed){hub.TxClosed, l.engine.TxClosed},
		CaptionPartial: hub.CaptionPartial,
		Transcript:     []func(contracts.TopicTranscript){hub.Caption, l.engine.Transcript},
		Attribution:    hub.Highlight,
		FeedHealth:     hub.FeedHealth,
		EventConfirmed: []func(contracts.TopicEventConfirmed){hub.Event, func(contracts.TopicEventConfirmed) { api.InvalidateHome() }},
		FollowChange:   hub.Follow,
	}
	bg.Go(func() {
		t := fanout.Tailer{Brokers: l.cfg.Brokers, Router: router, Log: l.log.With("component", "fanout")}
		if err := t.Run(ctx); err != nil {
			l.log.Error("fan-out consumer stopped", "component", "fanout", "err", err)
		}
	})
}
