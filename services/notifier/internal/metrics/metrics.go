// Package metrics defines the notifier's Prometheus metrics (docs/BACKEND.md §7).
package metrics

import (
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

var reg = prometheus.NewRegistry()

func counterVec(name, help string, labels ...string) *prometheus.CounterVec {
	c := prometheus.NewCounterVec(prometheus.CounterOpts{Name: name, Help: help}, labels)
	reg.MustRegister(c)
	return c
}

var (
	// PushSent counts device deliveries and request outcomes in the sender: sent, dry_run,
	// invalid_token, retry_exhausted, error, duplicate, stale, cancelled.
	PushSent = counterVec("push_sent_total", "Push sends by result.", "result")
	// PushFanout counts events.confirmed handling: matched (push.requests produced), requeued,
	// no_match, not_published, unknown_event, stale, blocked, invalid.
	PushFanout = counterVec("push_fanout_total", "Fan-out results per event or per user.", "result")
	// PushSuppressed counts users not pushed: cap, quiet_hours, no_token, dedupe, tier, hijack, banter.
	PushSuppressed = counterVec("push_suppressed_total", "Pushes suppressed by reason.", "reason")
	// TrialReminders counts scheduled_push changes: scheduled, cancelled, enqueued, deferred, expired.
	TrialReminders = counterVec("push_trial_reminders_total", "Trial reminder schedule changes by result.", "result")
	// TokensDeleted counts push tokens removed after APNs/FCM reported them invalid.
	TokensDeleted = counterVec("push_tokens_deleted_total", "Invalid push tokens deleted, by platform.", "platform")
	// DLQ counts records moved to a dead-letter topic.
	DLQ = counterVec("notifier_dlq_total", "Records sent to <topic>.dlq.<group>.", "topic")
	// SendSeconds is the provider round trip per device send.
	SendSeconds = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name: "push_send_seconds", Help: "APNs/FCM round trip per device send (including retries).",
		Buckets: []float64{.01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10},
	}, []string{"platform"})
	// ConsumerLag follows the BACKEND.md name consumer_lag_messages{group,topic}.
	ConsumerLag = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "consumer_lag_messages", Help: "Messages behind the partition high watermark.",
	}, []string{"group", "topic"})
	// SchedulerLeader is 1 while this instance drains scheduled_push.
	SchedulerLeader = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "push_scheduler_leader", Help: "1 while this instance holds the scheduled_push drain lock.",
	})
)

func init() {
	reg.MustRegister(SendSeconds, ConsumerLag, SchedulerLeader,
		collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
}

// Handler serves /metrics.
func Handler() http.Handler { return promhttp.HandlerFor(reg, promhttp.HandlerOpts{}) }
