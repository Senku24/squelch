// Package metrics holds the relay's Prometheus metrics (contracts/relay.md §4 plus a few
// operational extras).
package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
)

// Metrics is the relay's metric set on its own registry.
type Metrics struct {
	Registry *prometheus.Registry

	PartsPublished    *prometheus.CounterVec // feed, codec
	LateFrames        *prometheus.CounterVec // feed
	SilenceFrames     *prometheus.CounterVec // feed
	UpstreamConnected *prometheus.GaugeVec   // feed
	Requests          *prometheus.CounterVec // kind, code
	BlockingWait      prometheus.Histogram

	DroppedFrames     *prometheus.CounterVec // feed, reason
	AACRestarts       *prometheus.CounterVec // feed
	Discontinuities   *prometheus.CounterVec // feed
	FeedsServed       prometheus.Gauge
	FeedRefreshErrors prometheus.Counter
}

// New registers every metric on a fresh registry.
func New() *Metrics {
	r := prometheus.NewRegistry()
	f := func(c prometheus.Collector) { r.MustRegister(c) }
	m := &Metrics{
		Registry: r,
		PartsPublished: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "relay_parts_published_total", Help: "LL-HLS parts published.",
		}, []string{"feed", "codec"}),
		LateFrames: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "relay_late_frames_total", Help: "Frames that arrived after their slot was published (carrier re-anchored).",
		}, []string{"feed"}),
		SilenceFrames: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "relay_silence_frames_total", Help: "20 ms slots filled with the silence packet.",
		}, []string{"feed"}),
		UpstreamConnected: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "relay_upstream_connected", Help: "1 while the live stream from the ingest owner is up.",
		}, []string{"feed"}),
		Requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "relay_requests_total", Help: "Origin requests by kind and status code.",
		}, []string{"kind", "code"}),
		BlockingWait: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name: "relay_blocking_wait_seconds", Help: "Time blocking playlist reloads and preload-hint requests waited.",
			Buckets: []float64{0.01, 0.05, 0.1, 0.2, 0.4, 0.8, 1.6, 3.2, 6.4},
		}),
		DroppedFrames: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "relay_dropped_frames_total", Help: "Audio frames dropped before packaging.",
		}, []string{"feed", "reason"}),
		AACRestarts: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "relay_aac_encoder_restarts_total", Help: "AAC fallback encoder (ffmpeg) starts after a failure.",
		}, []string{"feed"}),
		Discontinuities: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "relay_timeline_skips_total", Help: "Times the packager fell too far behind and skipped ahead.",
		}, []string{"feed"}),
		FeedsServed: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "relay_feeds_served", Help: "Live feeds being packaged.",
		}),
		FeedRefreshErrors: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "relay_feed_refresh_errors_total", Help: "Failed reads of the live feed set.",
		}),
	}
	for _, c := range []prometheus.Collector{m.PartsPublished, m.LateFrames, m.SilenceFrames, m.UpstreamConnected,
		m.Requests, m.BlockingWait, m.DroppedFrames, m.AACRestarts, m.Discontinuities, m.FeedsServed, m.FeedRefreshErrors,
		collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{})} {
		f(c)
	}
	return m
}

// ForgetFeed removes a feed's label values when it stops being served.
func (m *Metrics) ForgetFeed(feed string) {
	l := prometheus.Labels{"feed": feed}
	m.PartsPublished.DeletePartialMatch(l)
	m.LateFrames.DeletePartialMatch(l)
	m.SilenceFrames.DeletePartialMatch(l)
	m.UpstreamConnected.DeletePartialMatch(l)
	m.DroppedFrames.DeletePartialMatch(l)
	m.AACRestarts.DeletePartialMatch(l)
	m.Discontinuities.DeletePartialMatch(l)
}
