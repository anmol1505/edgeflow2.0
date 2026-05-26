package observability

import (
	"log/slog"
	"net/http"
	"sync"
	"time"
)

// Trace represents a single request trace captured by the tracing middleware.
// Traces are stored in a ring buffer for recent-request debugging.
type Trace struct {
	// RequestID is the unique identifier for this request.
	RequestID string `json:"request_id"`

	// Method is the HTTP method (GET, POST, etc.).
	Method string `json:"method"`

	// Path is the request URL path.
	Path string `json:"path"`

	// StartTime records when the request was received.
	StartTime time.Time `json:"start_time"`

	// Duration is the total time spent processing the request.
	Duration time.Duration `json:"duration"`

	// StatusCode is the HTTP status code returned to the client.
	StatusCode int `json:"status_code"`

	// CacheStatus indicates how the cache was used: HIT, MISS, or BYPASS.
	CacheStatus string `json:"cache_status"`

	// Origin is the name of the origin server that handled the request.
	Origin string `json:"origin"`

	// Error contains any error message if the request failed.
	Error string `json:"error,omitempty"`
}

// Tracer collects request traces in a thread-safe ring buffer for
// debugging and observability. It retains the most recent maxTraces entries,
// evicting the oldest when the buffer is full.
type Tracer struct {
	traces    []Trace
	mu        sync.RWMutex
	maxTraces int
	pos       int  // next write position in the ring buffer
	full      bool // whether the ring buffer has wrapped around
	logger    *slog.Logger
}

// NewTracer creates a Tracer that retains the most recent maxTraces traces.
// If maxTraces is <= 0 it defaults to 1000.
func NewTracer(maxTraces int, logger *slog.Logger) *Tracer {
	if maxTraces <= 0 {
		maxTraces = 1000
	}
	return &Tracer{
		traces:    make([]Trace, maxTraces),
		maxTraces: maxTraces,
		logger:    logger.With("component", "tracer"),
	}
}

// Record adds a trace to the ring buffer. When the buffer is full the oldest
// trace is overwritten.
func (t *Tracer) Record(trace Trace) {
	t.mu.Lock()
	defer t.mu.Unlock()

	t.traces[t.pos] = trace
	t.pos++
	if t.pos >= t.maxTraces {
		t.pos = 0
		t.full = true
	}
}

// Recent returns the n most recent traces in reverse-chronological order.
// If fewer than n traces have been recorded, all available traces are returned.
func (t *Tracer) Recent(n int) []Trace {
	t.mu.RLock()
	defer t.mu.RUnlock()

	// Determine how many traces are actually stored.
	total := t.pos
	if t.full {
		total = t.maxTraces
	}

	if n <= 0 || n > total {
		n = total
	}

	if n == 0 {
		return nil
	}

	result := make([]Trace, n)
	for i := 0; i < n; i++ {
		// Walk backwards from the most recent entry.
		idx := t.pos - 1 - i
		if idx < 0 {
			idx += t.maxTraces
		}
		result[i] = t.traces[idx]
	}

	return result
}

// tracingContextKey is an unexported type to avoid context-key collisions with
// the tracing middleware.
type tracingContextKey string

const (
	// traceCacheStatusKey stores the cache status in the request context.
	traceCacheStatusKey tracingContextKey = "trace_cache_status"
	// traceOriginKey stores the origin name in the request context.
	traceOriginKey tracingContextKey = "trace_origin"
)

// TracingMiddleware returns an HTTP middleware that creates a Trace for each
// request and records it after the response has been written. It captures the
// request ID from context (set by RequestLogMiddleware), status code, duration,
// and any cache/origin metadata placed in the request context by downstream
// handlers.
func (t *Tracer) TracingMiddleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()

			requestID := RequestIDFromContext(r.Context())
			if requestID == "" {
				requestID = r.Header.Get(RequestIDHeader)
			}

			rec := &traceResponseRecorder{
				ResponseWriter: w,
				statusCode:     http.StatusOK,
			}

			next.ServeHTTP(rec, r)

			duration := time.Since(start)

			// Extract cache and origin metadata from context if set by
			// downstream handlers.
			cacheStatus, _ := r.Context().Value(traceCacheStatusKey).(string)
			origin, _ := r.Context().Value(traceOriginKey).(string)

			trace := Trace{
				RequestID:   requestID,
				Method:      r.Method,
				Path:        r.URL.Path,
				StartTime:   start,
				Duration:    duration,
				StatusCode:  rec.statusCode,
				CacheStatus: cacheStatus,
				Origin:      origin,
			}

			t.Record(trace)

			t.logger.Debug("request traced",
				slog.String("request_id", trace.RequestID),
				slog.String("method", trace.Method),
				slog.String("path", trace.Path),
				slog.Int("status", trace.StatusCode),
				slog.Duration("duration", trace.Duration),
				slog.String("cache_status", trace.CacheStatus),
				slog.String("origin", trace.Origin),
			)
		})
	}
}

// traceResponseRecorder wraps http.ResponseWriter to capture the status code
// for tracing purposes.
type traceResponseRecorder struct {
	http.ResponseWriter
	statusCode  int
	wroteHeader bool
}

// WriteHeader captures the status code before delegating to the underlying writer.
func (rr *traceResponseRecorder) WriteHeader(code int) {
	if !rr.wroteHeader {
		rr.statusCode = code
		rr.wroteHeader = true
	}
	rr.ResponseWriter.WriteHeader(code)
}

// Write delegates to the underlying writer, recording an implicit 200 if
// WriteHeader was never called.
func (rr *traceResponseRecorder) Write(b []byte) (int, error) {
	if !rr.wroteHeader {
		rr.WriteHeader(http.StatusOK)
	}
	return rr.ResponseWriter.Write(b)
}

// Flush implements http.Flusher by delegating to the wrapped writer.
func (rr *traceResponseRecorder) Flush() {
	if f, ok := rr.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
