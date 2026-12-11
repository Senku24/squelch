package telemetry

import "github.com/prometheus/client_golang/prometheus"

// WP9/WP12/WP15 request metrics (workers register their own: clipworker, retention).
var (
	ClipsRequested = f.NewCounterVec(prometheus.CounterOpts{Name: "api_clips_requested_total",
		Help: "POST /v1/clips by result: created, replayed (same Idempotency-Key), key_reused, tier_window, upgrade_required, daily_cap."}, []string{"result"})
	ClipURLs = f.NewCounterVec(prometheus.CounterOpts{Name: "api_clip_urls_issued_total",
		Help: "Signed clip URLs issued by kind (audio, video)."}, []string{"kind"})
	PositionsReplayed = f.NewCounterVec(prometheus.CounterOpts{Name: "api_replay_positions_total",
		Help: "GET /v1/positions by result: ok, truncated, tier_window."}, []string{"result"})
	Searches = f.NewCounterVec(prometheus.CounterOpts{Name: "api_search_total",
		Help: "Searches by first result kind: flight, airport, center, none."}, []string{"first"})
	StampsAwarded = f.NewCounterVec(prometheus.CounterOpts{Name: "api_stamps_awarded_total",
		Help: "Logbook stamps awarded by stamp id."}, []string{"stamp"})
	PrivacyRequests = f.NewCounterVec(prometheus.CounterOpts{Name: "api_privacy_requests_total",
		Help: "Privacy requests by kind (delete, export) and result."}, []string{"kind", "result"})
)
