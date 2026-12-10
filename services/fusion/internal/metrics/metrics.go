// Package metrics defines fusion's Prometheus metrics (docs/BACKEND.md §7).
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

func counter(name, help string) prometheus.Counter {
	c := prometheus.NewCounter(prometheus.CounterOpts{Name: name, Help: help})
	reg.MustRegister(c)
	return c
}

func gauge(name, help string) prometheus.Gauge {
	g := prometheus.NewGauge(prometheus.GaugeOpts{Name: name, Help: help})
	reg.MustRegister(g)
	return g
}

var (
	// PositionsIn counts raw fixes by source and outcome (accepted, started, duplicate,
	// out_of_order, superseded, outlier, blocked, invalid, future).
	PositionsIn = counterVec("fusion_positions_in_total", "Raw ADS-B fixes consumed, by source and result.", "source", "result")
	// Written counts aircraft_position rows inserted (conflicts on replay excluded).
	Written      = counter("fusion_positions_written_total", "aircraft_position rows inserted.")
	WriteErrors  = counter("fusion_write_errors_total", "Failed aircraft_position batch writes (retried).")
	Pending      = gauge("fusion_pending_rows", "Fused rows waiting for a successful database write.")
	PendingDrop  = counter("fusion_pending_dropped_total", "Fused rows dropped because the pending buffer was full.")
	Published    = counter("fusion_positions_published_total", "positions.fused messages produced.")
	PublishError = counter("fusion_publish_errors_total", "Failed positions.fused produce calls.")
	Tracks       = gauge("fusion_tracks_active", "Aircraft tracks held in memory.")
	TickSeconds  = prometheus.NewHistogram(prometheus.HistogramOpts{
		Name: "fusion_tick_seconds", Help: "Time to emit, write and publish one 1 Hz tick.",
		Buckets: []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5},
	})
	// ConsumerLag follows the BACKEND.md name consumer_lag_messages{group,topic}.
	ConsumerLag = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "consumer_lag_messages", Help: "Messages behind the partition high watermark.",
	}, []string{"group", "topic"})

	ADSBLolRequests  = counterVec("adsblol_requests_total", "adsb.lol requests by result (ok, http_5xx, http_429, http_4xx, error, skipped_open).", "result")
	ADSBLolBreaker   = gauge("adsblol_breaker_state", "adsb.lol circuit breaker: 0 closed, 1 half-open, 2 open.")
	ADSBLolLeader    = gauge("adsblol_poller_leader", "1 while this instance holds the adsb.lol poller lock.")
	ADSBLolPositions = counterVec("adsblol_positions_total", "adsb.lol aircraft by result (published, blocked, ladd_flag, invalid, stale).", "result")

	BlocklistSize     = gauge("blocklist_size", "Blocked icao24 addresses in memory.")
	BlocklistRefresh  = counterVec("blocklist_refresh_total", "Block list reloads by result.", "result")
	BlockedPurged     = counter("blocked_positions_purged_total", "Stored positions deleted for newly blocked aircraft.")
	LADDImports       = counterVec("ladd_import_total", "Nightly LADD imports by result (ok, skipped, refused_shrink, error).", "result")
	RegistryUpserts   = counter("aircraft_registry_upserts_total", "aircraft rows inserted or completed from adsb.lol metadata.")
	RegistryLookupErr = counter("aircraft_registry_lookup_errors_total", "Failed aircraft registry lookups.")
)

func init() {
	reg.MustRegister(TickSeconds, ConsumerLag, collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
}

// Handler serves /metrics.
func Handler() http.Handler { return promhttp.HandlerFor(reg, promhttp.HandlerOpts{}) }
