// Package observability provides structured logging, request tracing, and
// instrumentation utilities for EdgeFlow.
//
// It uses Go's stdlib [log/slog] for structured logging and generates
// cryptographically random request IDs for distributed tracing.
package observability

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/anmolseth/edgeflow/internal/config"
)

// contextKey is an unexported type to avoid context-key collisions.
type contextKey string

const (
	// RequestIDKey is the context key used to store and retrieve the request ID.
	RequestIDKey contextKey = "request_id"

	// RequestIDHeader is the HTTP header name used for the request ID.
	RequestIDHeader = "X-Request-ID"
)

// NewLogger creates a configured [slog.Logger] based on the given
// [config.LoggingConfig]. The logger writes to stdout using either JSON or
// text format and respects the configured minimum level.
//
// The returned [slog.LevelVar] can be used to change the log level at runtime
// without restarting the process.
func NewLogger(cfg config.LoggingConfig) (*slog.Logger, *slog.LevelVar) {
	level := new(slog.LevelVar)

	switch cfg.Level {
	case "debug":
		level.Set(slog.LevelDebug)
	case "info":
		level.Set(slog.LevelInfo)
	case "warn":
		level.Set(slog.LevelWarn)
	case "error":
		level.Set(slog.LevelError)
	default:
		level.Set(slog.LevelInfo)
	}

	opts := &slog.HandlerOptions{
		Level:     level,
		AddSource: cfg.Level == "debug",
	}

	var handler slog.Handler
	switch cfg.Format {
	case "text":
		handler = slog.NewTextHandler(os.Stdout, opts)
	default:
		handler = slog.NewJSONHandler(os.Stdout, opts)
	}

	logger := slog.New(handler)
	return logger, level
}

// GenerateRequestID produces a 16-byte (128-bit) hex-encoded request ID using
// [crypto/rand]. The result is formatted as a UUID-like string
// (xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx) for readability.
func GenerateRequestID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		// Fallback: this should essentially never happen on a properly
		// functioning OS, but degrade gracefully.
		return fmt.Sprintf("fallback-%d", time.Now().UnixNano())
	}

	h := hex.EncodeToString(b)
	return fmt.Sprintf("%s-%s-%s-%s-%s", h[0:8], h[8:12], h[12:16], h[16:20], h[20:32])
}

// RequestIDFromContext retrieves the request ID stored in ctx. If no ID is
// present it returns an empty string.
func RequestIDFromContext(ctx context.Context) string {
	id, _ := ctx.Value(RequestIDKey).(string)
	return id
}

// responseRecorder wraps an [http.ResponseWriter] to capture the status code
// written by downstream handlers, enabling access-log middleware.
type responseRecorder struct {
	http.ResponseWriter
	statusCode  int
	wroteHeader bool
	bytesWritten int
}

// WriteHeader captures the status code before delegating to the underlying writer.
func (rr *responseRecorder) WriteHeader(code int) {
	if !rr.wroteHeader {
		rr.statusCode = code
		rr.wroteHeader = true
	}
	rr.ResponseWriter.WriteHeader(code)
}

// Write captures the number of bytes written and delegates to the underlying writer.
func (rr *responseRecorder) Write(b []byte) (int, error) {
	if !rr.wroteHeader {
		rr.WriteHeader(http.StatusOK)
	}
	n, err := rr.ResponseWriter.Write(b)
	rr.bytesWritten += n
	return n, err
}

// Flush implements [http.Flusher] by delegating to the wrapped writer if it
// supports flushing.
func (rr *responseRecorder) Flush() {
	if f, ok := rr.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// RequestLogMiddleware returns an [http.Handler] middleware that logs every
// request with structured fields including method, path, status code,
// response duration, and request ID.
//
// If the incoming request does not carry an X-Request-ID header, a new one is
// generated and injected into the request context and response headers.
func RequestLogMiddleware(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()

			// Extract or generate request ID.
			requestID := r.Header.Get(RequestIDHeader)
			if requestID == "" {
				requestID = GenerateRequestID()
			}

			// Store the request ID in context for downstream use.
			ctx := context.WithValue(r.Context(), RequestIDKey, requestID)
			r = r.WithContext(ctx)

			// Echo the request ID back to the caller.
			w.Header().Set(RequestIDHeader, requestID)

			rec := &responseRecorder{
				ResponseWriter: w,
				statusCode:     http.StatusOK,
			}

			next.ServeHTTP(rec, r)

			duration := time.Since(start)

			// Choose log level based on status code.
			logLevel := slog.LevelInfo
			if rec.statusCode >= 500 {
				logLevel = slog.LevelError
			} else if rec.statusCode >= 400 {
				logLevel = slog.LevelWarn
			}

			logger.LogAttrs(r.Context(), logLevel, "request completed",
				slog.String("method", r.Method),
				slog.String("path", r.URL.Path),
				slog.String("query", r.URL.RawQuery),
				slog.Int("status", rec.statusCode),
				slog.Int("bytes", rec.bytesWritten),
				slog.Duration("duration", duration),
				slog.String("request_id", requestID),
				slog.String("remote_addr", r.RemoteAddr),
				slog.String("user_agent", r.UserAgent()),
			)
		})
	}
}
