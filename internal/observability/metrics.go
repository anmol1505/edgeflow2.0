// Package observability provides structured logging, request tracing, and
// instrumentation utilities for EdgeFlow.

package observability

import (
	"net/http"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// Metrics holds all Prometheus metrics for EdgeFlow.
//
// Counters and histograms are partitioned by HTTP method, status code, and
// route. Cache metrics track hit/miss rates. All metrics use the supplied
// namespace (typically "edgeflow") as a prefix.
type Metrics struct {
	// RequestsTotal counts completed HTTP requests by method, status, and route.
	RequestsTotal *prometheus.CounterVec

	// RequestDuration observes request latency in seconds by method and route.
	RequestDuration *prometheus.HistogramVec

	// CacheHitsTotal counts the total number of cache hits.
	CacheHitsTotal prometheus.Counter

	// CacheMissesTotal counts the total number of cache misses.
	CacheMissesTotal prometheus.Counter

	// CacheHitRatio tracks the current cache hit ratio as a gauge (0.0–1.0).
	CacheHitRatio prometheus.Gauge

	// OriginErrorsTotal counts errors returned by each origin server.
	OriginErrorsTotal *prometheus.CounterVec

	// ActiveConnections tracks the number of in-flight proxy connections.
	ActiveConnections prometheus.Gauge

	// ResponseSizeBytes observes response body sizes in bytes by method and route.
	ResponseSizeBytes *prometheus.HistogramVec
}

// NewMetrics creates a new Metrics instance with the given Prometheus namespace.
// All metric names are prefixed with namespace (e.g. "edgeflow_requests_total").
func NewMetrics(namespace string) *Metrics {
	return &Metrics{
		RequestsTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Namespace: namespace,
				Name:      "requests_total",
				Help:      "Total number of HTTP requests processed, partitioned by method, status code, and route.",
			},
			[]string{"method", "status", "route"},
		),
		RequestDuration: prometheus.NewHistogramVec(
			prometheus.HistogramOpts{
				Namespace: namespace,
				Name:      "request_duration_seconds",
				Help:      "Histogram of request durations in seconds, partitioned by method and route.",
				Buckets:   []float64{.001, .005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10},
			},
			[]string{"method", "route"},
		),
		CacheHitsTotal: prometheus.NewCounter(
			prometheus.CounterOpts{
				Namespace: namespace,
				Name:      "cache_hits_total",
				Help:      "Total number of cache hits.",
			},
		),
		CacheMissesTotal: prometheus.NewCounter(
			prometheus.CounterOpts{
				Namespace: namespace,
				Name:      "cache_misses_total",
				Help:      "Total number of cache misses.",
			},
		),
		CacheHitRatio: prometheus.NewGauge(
			prometheus.GaugeOpts{
				Namespace: namespace,
				Name:      "cache_hit_ratio",
				Help:      "Current cache hit ratio (0.0 to 1.0).",
			},
		),
		OriginErrorsTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Namespace: namespace,
				Name:      "origin_errors_total",
				Help:      "Total number of errors from origin servers, partitioned by origin name.",
			},
			[]string{"origin"},
		),
		ActiveConnections: prometheus.NewGauge(
			prometheus.GaugeOpts{
				Namespace: namespace,
				Name:      "active_connections",
				Help:      "Number of currently active (in-flight) proxy connections.",
			},
		),
		ResponseSizeBytes: prometheus.NewHistogramVec(
			prometheus.HistogramOpts{
				Namespace: namespace,
				Name:      "response_size_bytes",
				Help:      "Histogram of response body sizes in bytes, partitioned by method and route.",
				Buckets:   prometheus.ExponentialBuckets(100, 10, 7), // 100B to 100MB
			},
			[]string{"method", "route"},
		),
	}
}

// Register registers all metrics with the given Prometheus registerer.
// It returns the first error encountered, if any.
func (m *Metrics) Register(reg prometheus.Registerer) error {
	collectors := []prometheus.Collector{
		m.RequestsTotal,
		m.RequestDuration,
		m.CacheHitsTotal,
		m.CacheMissesTotal,
		m.CacheHitRatio,
		m.OriginErrorsTotal,
		m.ActiveConnections,
		m.ResponseSizeBytes,
	}

	for _, c := range collectors {
		if err := reg.Register(c); err != nil {
			return err
		}
	}
	return nil
}

// statusRecorder wraps an http.ResponseWriter to capture the HTTP status code
// and response size for metrics recording.
type statusRecorder struct {
	http.ResponseWriter
	statusCode   int
	bytesWritten int
	wroteHeader  bool
}

// WriteHeader captures the status code before delegating to the underlying writer.
func (sr *statusRecorder) WriteHeader(code int) {
	if !sr.wroteHeader {
		sr.statusCode = code
		sr.wroteHeader = true
	}
	sr.ResponseWriter.WriteHeader(code)
}

// Write captures response bytes and delegates to the underlying writer.
func (sr *statusRecorder) Write(b []byte) (int, error) {
	if !sr.wroteHeader {
		sr.WriteHeader(http.StatusOK)
	}
	n, err := sr.ResponseWriter.Write(b)
	sr.bytesWritten += n
	return n, err
}

// Flush implements http.Flusher by delegating to the wrapped writer if it
// supports flushing.
func (sr *statusRecorder) Flush() {
	if f, ok := sr.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// MetricsMiddleware returns an HTTP middleware that records Prometheus metrics
// for every request: total request count (by method, status, route), request
// duration, response body size, and active connection gauge.
func (m *Metrics) MetricsMiddleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			route := r.URL.Path

			m.ActiveConnections.Inc()
			defer m.ActiveConnections.Dec()

			rec := &statusRecorder{
				ResponseWriter: w,
				statusCode:     http.StatusOK,
			}

			next.ServeHTTP(rec, r)

			duration := time.Since(start).Seconds()
			status := strconv.Itoa(rec.statusCode)

			m.RequestsTotal.WithLabelValues(r.Method, status, route).Inc()
			m.RequestDuration.WithLabelValues(r.Method, route).Observe(duration)
			m.ResponseSizeBytes.WithLabelValues(r.Method, route).Observe(float64(rec.bytesWritten))
		})
	}
}
