// Package metrics holds ingest's Prometheus metrics (docs/BACKEND.md §7).
package metrics

import (
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Registry holds every ingest metric.
var Registry = prometheus.NewRegistry()

var f = promauto.With(Registry)

var (
	Sessions        = f.NewGauge(prometheus.GaugeOpts{Name: "ingest_edge_sessions", Help: "Connected edge sessions."})
	SessionsTotal   = f.NewCounterVec(prometheus.CounterOpts{Name: "ingest_edge_sessions_total", Help: "Edge sessions by outcome."}, []string{"result"})
	Frames          = f.NewCounterVec(prometheus.CounterOpts{Name: "ingest_edge_frames_total", Help: "Edge frames received by type."}, []string{"type"})
	SeqGapFrames    = f.NewCounterVec(prometheus.CounterOpts{Name: "ingest_seq_gap_frames_total", Help: "Live audio frames missing from seq gaps (live is lossy)."}, []string{"feed"})
	LastPacketAge   = f.NewGaugeVec(prometheus.GaugeOpts{Name: "feed_last_packet_age_seconds", Help: "Seconds since the last audio or health frame."}, []string{"feed"})
	SquelchDuty     = f.NewGaugeVec(prometheus.GaugeOpts{Name: "feed_squelch_duty_ratio", Help: "Edge-reported squelch duty."}, []string{"feed"})
	SNR             = f.NewGaugeVec(prometheus.GaugeOpts{Name: "feed_snr_db", Help: "Edge-reported SNR."}, []string{"feed"})
	FeedState       = f.NewGaugeVec(prometheus.GaugeOpts{Name: "feed_state", Help: "1 for the feed's current state."}, []string{"feed", "state"})
	Transmissions   = f.NewCounterVec(prometheus.CounterOpts{Name: "ingest_transmissions_total", Help: "Transmissions stored by source."}, []string{"source"})
	WriteFailures   = f.NewCounter(prometheus.CounterOpts{Name: "ingest_write_failures_total", Help: "Transmission writes that failed after retries."})
	WriteSeconds    = f.NewHistogram(prometheus.HistogramOpts{Name: "ingest_write_seconds", Help: "Upload + insert time per transmission.", Buckets: prometheus.DefBuckets})
	BackfillReqs    = f.NewCounter(prometheus.CounterOpts{Name: "ingest_backfill_requests_total", Help: "backfill_request frames sent."})
	BackfillUploads = f.NewCounterVec(prometheus.CounterOpts{Name: "ingest_backfill_uploads_total", Help: "Backfill uploads by result."}, []string{"result"})
	BackfillFrames  = f.NewCounter(prometheus.CounterOpts{Name: "ingest_backfill_frames_total", Help: "Frames stored from backfill."})
	ClockOffset     = f.NewGaugeVec(prometheus.GaugeOpts{Name: "ingest_receiver_clock_offset_ms", Help: "Receiver-reported clock offset."}, []string{"receiver"})
	Positions       = f.NewCounterVec(prometheus.CounterOpts{Name: "ingest_positions_total", Help: "ADS-B messages by outcome."}, []string{"result"})
	LiveSubscribers = f.NewGauge(prometheus.GaugeOpts{Name: "ingest_live_subscribers", Help: "Relay live-stream subscribers."})
	BusBacklog      = f.NewGauge(prometheus.GaugeOpts{Name: "ingest_bus_backlog_messages", Help: "Messages queued for Redpanda."})
	BusDropped      = f.NewCounter(prometheus.CounterOpts{Name: "ingest_bus_dropped_total", Help: "Messages dropped because the bus queue was full."})
	LeaseConflicts  = f.NewCounter(prometheus.CounterOpts{Name: "ingest_lease_conflicts_total", Help: "Sessions refused because another instance owns a feed."})
)

func init() {
	Registry.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
}

// Handler serves /metrics.
func Handler() http.Handler { return promhttp.HandlerFor(Registry, promhttp.HandlerOpts{}) }
