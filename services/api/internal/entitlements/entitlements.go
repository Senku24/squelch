// Package entitlements turns RevenueCat purchases into entitlement rows.
//
// Three pieces:
//   - WebhookHandler: RevenueCat v1 webhooks. Idempotent on event.id (store_event), ordered by
//     event_timestamp_ms (entitlement.last_event_at), outbox row on every real change.
//   - ReconcileUser / RunReconcile: compare our rows with the RevenueCat REST API and fix drift.
//   - RunOutbox: drain the outbox table to the event bus in id order.
//
// See docs/BACKEND.md §4 and §6, docs/BUSINESS_LOGIC.md §5–7 and docs/ACCEPTANCE.md A5.
package entitlements

import (
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
)

// Topic is the outbox / bus topic for entitlement changes (contracts/events.md).
const Topic = "entitlement.changes"

const (
	defaultAPIBase        = "https://api.revenuecat.com"
	defaultReconcileEvery = 24 * time.Hour
	maxWebhookBody        = 1 << 20
)

// Config configures the RevenueCat integration.
type Config struct {
	WebhookSecret  string        // REVENUECAT_WEBHOOK_SECRET; webhook requires `Authorization: Bearer <secret>`
	APIKey         string        // REVENUECAT_API_KEY (secret key for REST v1); empty disables reconcile
	APIBase        string        // default https://api.revenuecat.com
	ReconcileEvery time.Duration // default 24h
	HTTPClient     *http.Client  // default: 10 s timeout
}

// Service handles webhooks and reconciliation.
type Service struct {
	pool *pgxpool.Pool
	cfg  Config
	log  *slog.Logger
	now  func() time.Time

	// reconcilePace is the pause between users in a reconcile pass (RevenueCat rate limits).
	reconcilePace time.Duration
	noKeyOnce     sync.Once
}

// New builds a Service. pool may be nil only in tests that never touch the database.
func New(pool *pgxpool.Pool, cfg Config, log *slog.Logger) *Service {
	if cfg.APIBase == "" {
		cfg.APIBase = defaultAPIBase
	}
	cfg.APIBase = strings.TrimRight(cfg.APIBase, "/")
	if cfg.ReconcileEvery <= 0 {
		cfg.ReconcileEvery = defaultReconcileEvery
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: 10 * time.Second}
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Service{
		pool:          pool,
		cfg:           cfg,
		log:           log.With("component", "entitlements"),
		now:           time.Now,
		reconcilePace: 100 * time.Millisecond,
	}
}

var (
	mismatchTotal = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "entitlement_mismatch_total",
		Help: "Entitlement rows that differed from RevenueCat during reconcile.",
	})
	webhooksTotal = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "revenuecat_webhooks_total",
		Help: "RevenueCat webhooks received, by event type and result.",
	}, []string{"type", "result"})
	outboxSentTotal = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "outbox_sent_total",
		Help: "Outbox rows published to the bus, by topic.",
	}, []string{"topic"})
	outboxErrorsTotal = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "outbox_publish_errors_total",
		Help: "Outbox publish attempts that failed and will be retried.",
	})
)

// Metrics returns the collectors this package updates. Register them once.
func Metrics() []prometheus.Collector {
	return []prometheus.Collector{mismatchTotal, webhooksTotal, outboxSentTotal, outboxErrorsTotal}
}

// Webhook results (label values for revenuecat_webhooks_total).
const (
	resApplied      = "applied"
	resUnchanged    = "unchanged" // older or identical to what we hold
	resDuplicate    = "duplicate"
	resUnknownUser  = "unknown_user"
	resSkipped      = "skipped"
	resStored       = "stored" // informational events (TEST, SUBSCRIBER_ALIAS)
	resBadRequest   = "bad_request"
	resUnauthorized = "unauthorized"
	resError        = "error"
)

// knownTypes bounds the label cardinality of revenuecat_webhooks_total.
var knownTypes = map[string]bool{
	"INITIAL_PURCHASE": true, "RENEWAL": true, "UNCANCELLATION": true, "PRODUCT_CHANGE": true,
	"TRANSFER": true, "CANCELLATION": true, "BILLING_ISSUE": true, "EXPIRATION": true,
	"NON_RENEWING_PURCHASE": true, "TEST": true, "SUBSCRIBER_ALIAS": true,
	"SUBSCRIPTION_PAUSED": true, "SUBSCRIPTION_EXTENDED": true, "TEMPORARY_ENTITLEMENT_GRANT": true,
	"REFUND_REVERSED": true, "INVOICE_ISSUANCE": true, "VIRTUAL_CURRENCY_TRANSACTION": true,
}

func typeLabel(t string) string {
	if knownTypes[t] {
		return t
	}
	return "OTHER"
}
