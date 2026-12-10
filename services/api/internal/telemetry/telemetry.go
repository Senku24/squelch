// Package telemetry holds the API's Prometheus metrics and OpenTelemetry setup.
package telemetry

import (
	"context"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
)

// Registry holds the API metrics.
var Registry = prometheus.NewRegistry()

var f = promauto.With(Registry)

var (
	Requests = f.NewCounterVec(prometheus.CounterOpts{Name: "http_requests_total", Help: "HTTP requests by route and status."}, []string{"route", "method", "code"})
	Duration = f.NewHistogramVec(prometheus.HistogramOpts{Name: "http_request_duration_seconds", Help: "HTTP request latency.",
		Buckets: []float64{.005, .01, .025, .05, .1, .2, .3, .5, 1, 2.5}}, []string{"route", "method"})
	StreamGrants = f.NewCounterVec(prometheus.CounterOpts{Name: "api_stream_grants_total", Help: "Stream URLs issued by rendition."}, []string{"rendition"})
	Replays      = f.NewCounterVec(prometheus.CounterOpts{Name: "api_replays_total", Help: "History requests by result."}, []string{"result"})
	RateLimited  = f.NewCounterVec(prometheus.CounterOpts{Name: "api_rate_limited_total", Help: "Requests refused by the rate limiter."}, []string{"class"})
	Sessions     = f.NewCounterVec(prometheus.CounterOpts{Name: "api_sessions_total", Help: "Sessions minted by kind."}, []string{"kind"})
)

func init() {
	Registry.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
}

// Handler serves /metrics.
func Handler() http.Handler { return promhttp.HandlerFor(Registry, promhttp.HandlerOpts{}) }

type recorder struct {
	http.ResponseWriter
	code int
}

func (r *recorder) WriteHeader(c int) { r.code = c; r.ResponseWriter.WriteHeader(c) }

// Unwrap lets http.ResponseController and the WebSocket upgrade reach the Hijacker.
func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// longLived routes are excluded from the latency histogram (a WebSocket "request" lasts as
// long as the connection and would wreck the API p95).
var longLived = map[string]bool{"/v1/ws": true}

// Middleware records RED metrics by chi route pattern and wraps the request in a trace span.
func Middleware(next http.Handler) http.Handler {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &recorder{ResponseWriter: w, code: http.StatusOK}
		next.ServeHTTP(rec, r)
		route := "unmatched"
		if rc := chi.RouteContext(r.Context()); rc != nil && rc.RoutePattern() != "" {
			route = rc.RoutePattern()
		}
		Requests.WithLabelValues(route, r.Method, strconv.Itoa(rec.code)).Inc()
		if !longLived[route] {
			Duration.WithLabelValues(route, r.Method).Observe(time.Since(start).Seconds())
		}
	})
	return otelhttp.NewHandler(h, "api", otelhttp.WithSpanNameFormatter(func(_ string, r *http.Request) string { return r.Method + " " + r.URL.Path }))
}

// InitTracing exports spans over OTLP/HTTP when OTEL_EXPORTER_OTLP_ENDPOINT is set; otherwise
// tracing stays a no-op. The returned function flushes on shutdown.
func InitTracing(ctx context.Context, service, version string) (func(context.Context) error, error) {
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{}))
	if os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") == "" && os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT") == "" {
		return func(context.Context) error { return nil }, nil
	}
	exp, err := otlptracehttp.New(ctx)
	if err != nil {
		return nil, err
	}
	tp := sdktrace.NewTracerProvider(sdktrace.WithBatcher(exp), sdktrace.WithResource(resource.NewSchemaless(
		semconv.ServiceName(service), semconv.ServiceVersion(version))))
	otel.SetTracerProvider(tp)
	return tp.Shutdown, nil
}
