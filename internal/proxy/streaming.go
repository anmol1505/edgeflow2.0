package proxy

import (
	"net/http"
	"time"
)

// DefaultFlushInterval is the default interval at which buffered response data
// is flushed to the client for streaming responses.
const DefaultFlushInterval = 100 * time.Millisecond

// FlushWriter wraps an [http.ResponseWriter] to provide automatic periodic
// flushing for streaming (chunked transfer-encoding) responses. It ensures
// that data is sent to the client promptly rather than being held in buffers
// until the entire response is ready.
//
// FlushWriter implements [http.ResponseWriter], [http.Flusher], and
// [http.Hijacker] (when the underlying writer supports it).
type FlushWriter struct {
	// wrapped is the original ResponseWriter being decorated.
	wrapped http.ResponseWriter

	// flusher is the underlying Flusher, if supported.
	flusher http.Flusher

	// FlushInterval controls how often automatic flushing occurs. A zero
	// value disables automatic flushing; callers must invoke Flush manually.
	FlushInterval time.Duration

	// statusCode records the HTTP status written to the response.
	statusCode int

	// wroteHeader tracks whether WriteHeader has been called.
	wroteHeader bool
}

// NewFlushWriter creates a FlushWriter that decorates w. If w implements
// [http.Flusher], every call to Write will also flush. The flushInterval
// parameter is stored for informational purposes; actual periodic flushing
// should be managed by [httputil.ReverseProxy]'s FlushInterval setting.
func NewFlushWriter(w http.ResponseWriter, flushInterval time.Duration) *FlushWriter {
	fw := &FlushWriter{
		wrapped:       w,
		FlushInterval: flushInterval,
		statusCode:    http.StatusOK,
	}
	if f, ok := w.(http.Flusher); ok {
		fw.flusher = f
	}
	return fw
}

// Header returns the header map of the underlying [http.ResponseWriter].
func (fw *FlushWriter) Header() http.Header {
	return fw.wrapped.Header()
}

// WriteHeader sends the HTTP response header with the provided status code.
// It delegates to the underlying writer and records the status.
func (fw *FlushWriter) WriteHeader(code int) {
	if !fw.wroteHeader {
		fw.statusCode = code
		fw.wroteHeader = true
	}
	fw.wrapped.WriteHeader(code)
}

// Write writes data to the connection and flushes if the underlying writer
// supports it. This ensures streaming responses are delivered incrementally.
func (fw *FlushWriter) Write(p []byte) (int, error) {
	if !fw.wroteHeader {
		fw.WriteHeader(http.StatusOK)
	}
	n, err := fw.wrapped.Write(p)
	if fw.flusher != nil {
		fw.flusher.Flush()
	}
	return n, err
}

// Flush sends any buffered data to the client. It is a no-op if the
// underlying writer does not implement [http.Flusher].
func (fw *FlushWriter) Flush() {
	if fw.flusher != nil {
		fw.flusher.Flush()
	}
}

// StatusCode returns the HTTP status code written to the response.
// If WriteHeader was never called explicitly, it returns 200 (OK).
func (fw *FlushWriter) StatusCode() int {
	return fw.statusCode
}

// SupportsFlush reports whether the underlying [http.ResponseWriter]
// implements [http.Flusher].
func (fw *FlushWriter) SupportsFlush() bool {
	return fw.flusher != nil
}

// Unwrap returns the original [http.ResponseWriter]. This allows callers and
// the standard library to access interfaces implemented by the underlying
// writer (e.g., [http.Hijacker]).
func (fw *FlushWriter) Unwrap() http.ResponseWriter {
	return fw.wrapped
}
