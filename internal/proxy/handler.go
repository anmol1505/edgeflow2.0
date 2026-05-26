package proxy

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/anmolseth/edgeflow/internal/cache"
	"github.com/anmolseth/edgeflow/internal/observability"
)

// healthResponse is the JSON body returned by the /health endpoint.
type healthResponse struct {
	Status    string `json:"status"`
	Timestamp string `json:"timestamp"`
	Version   string `json:"version"`
}

// NewHandler wraps a [Proxy] with a middleware chain and adds built-in
// endpoints (e.g. /health). The returned [http.Handler] is ready to be
// served by an [http.Server].
//
// The middleware chain is applied in the following order (outermost first):
//  1. Request logging (via [observability.RequestLogMiddleware])
//  2. Security middleware (IP filter, rate limit, validator — if provided)
//  3. Cache middleware (if cache is provided)
//  4. Response-time header injection
//  5. Proxy handler (or built-in endpoint)
//
// If responseCache is nil, the cache layer is skipped. If securityMiddleware
// is nil, the security layer is skipped.
func NewHandler(
	proxy *Proxy,
	logger *slog.Logger,
	responseCache cache.Cache,
	securityMiddleware func(http.Handler) http.Handler,
) http.Handler {
	mux := http.NewServeMux()

	// Built-in health endpoint.
	mux.HandleFunc("/health", healthHandler)

	// All other requests are forwarded to the proxy.
	mux.Handle("/", responseTimeMiddleware(proxy))

	// Build the middleware chain from innermost to outermost.
	var handler http.Handler = mux

	// Cache middleware wraps the mux so cache hits bypass the proxy entirely.
	if responseCache != nil {
		logger.Info("cache middleware enabled")
		handler = cache.Middleware(responseCache, logger)(handler)
	}

	// Security middleware wraps the cache layer so blocked requests never
	// reach the cache or proxy.
	if securityMiddleware != nil {
		logger.Info("security middleware enabled")
		handler = securityMiddleware(handler)
	}

	// Request logging is the outermost layer.
	handler = observability.RequestLogMiddleware(logger)(handler)

	return handler
}

// healthHandler responds with a JSON health-check payload. It is intentionally
// simple so that load balancers and monitoring systems can determine liveness
// without touching upstream origins.
func healthHandler(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.WriteHeader(http.StatusOK)

	resp := healthResponse{
		Status:    "ok",
		Timestamp: time.Now().UTC().Format(time.RFC3339),
		Version:   Version,
	}

	if err := json.NewEncoder(w).Encode(resp); err != nil {
		// Not much we can do if encoding fails after headers are sent.
		http.Error(w, `{"status":"error"}`, http.StatusInternalServerError)
	}
}

// responseTimeMiddleware wraps an [http.Handler] and injects an
// X-Response-Time header containing the total request-processing duration
// in milliseconds.
func responseTimeMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()

		// Wrap the writer so we can inject headers before the first write.
		rw := &responseTimeWriter{
			ResponseWriter: w,
			start:          start,
			headerWritten:  false,
		}

		next.ServeHTTP(rw, r)
	})
}

// responseTimeWriter injects the X-Response-Time header lazily, just before
// the first call to WriteHeader or Write.
type responseTimeWriter struct {
	http.ResponseWriter
	start         time.Time
	headerWritten bool
}

// WriteHeader injects the response-time header, then delegates.
func (rw *responseTimeWriter) WriteHeader(code int) {
	if !rw.headerWritten {
		elapsed := time.Since(rw.start)
		rw.ResponseWriter.Header().Set("X-Response-Time",
			fmt.Sprintf("%.3fms", float64(elapsed.Microseconds())/1000.0))
		rw.headerWritten = true
	}
	rw.ResponseWriter.WriteHeader(code)
}

// Write ensures the response-time header is set, then delegates.
func (rw *responseTimeWriter) Write(b []byte) (int, error) {
	if !rw.headerWritten {
		rw.WriteHeader(http.StatusOK)
	}
	return rw.ResponseWriter.Write(b)
}

// Flush delegates to the underlying writer's Flush method if available.
func (rw *responseTimeWriter) Flush() {
	if f, ok := rw.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
