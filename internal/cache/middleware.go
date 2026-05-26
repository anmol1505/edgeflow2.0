package cache

import (
	"bytes"
	"log/slog"
	"net/http"
	"strings"
)

// cacheableStatuses is the set of HTTP status codes eligible for caching.
var cacheableStatuses = map[int]bool{
	http.StatusOK:                  true,
	http.StatusMovedPermanently:    true,
	http.StatusNotModified:         true,
}

// Middleware returns an HTTP middleware that transparently caches responses.
//
// Behaviour:
//   - Only GET and HEAD requests are cached.
//   - Only responses with status 200, 301, or 304 are stored.
//   - Cache-Control directives no-cache, no-store, and private on either the
//     request or the response suppress caching.
//   - Conditional requests (If-None-Match) are handled: when the cached ETag
//     matches, a 304 Not Modified is returned without forwarding to upstream.
//   - An X-Cache response header is set to "HIT" or "MISS".
func Middleware(c Cache, logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Only cache safe, idempotent methods.
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				next.ServeHTTP(w, r)
				return
			}

			// Respect request-level Cache-Control directives.
			if shouldBypassCache(r.Header.Get("Cache-Control")) {
				w.Header().Set("X-Cache", "BYPASS")
				next.ServeHTTP(w, r)
				return
			}

			key := GenerateKey(r)

			// Attempt cache lookup.
			if entry, ok := c.Get(key); ok {
				// Handle conditional requests via If-None-Match.
				if entry.ETag != "" {
					ifNoneMatch := r.Header.Get("If-None-Match")
					if ifNoneMatch != "" && matchesETag(ifNoneMatch, entry.ETag) {
						w.Header().Set("X-Cache", "HIT")
						w.Header().Set("ETag", entry.ETag)
						w.WriteHeader(http.StatusNotModified)
						return
					}
				}

				// Serve cached response.
				logger.Debug("cache hit",
					slog.String("key", key),
					slog.Int("status", entry.StatusCode),
				)

				writeEntry(w, entry)
				w.Header().Set("X-Cache", "HIT")
				return
			}

			// Cache miss – forward to the next handler while recording the
			// response.
			logger.Debug("cache miss", slog.String("key", key))

			rec := &responseRecorder{
				ResponseWriter: w,
				statusCode:     http.StatusOK,
				body:           &bytes.Buffer{},
			}

			next.ServeHTTP(rec, r)

			// Only cache eligible responses.
			if !cacheableStatuses[rec.statusCode] {
				return
			}

			// Respect response-level Cache-Control directives.
			if shouldBypassCache(rec.Header().Get("Cache-Control")) {
				return
			}

			entry := &Entry{
				StatusCode: rec.statusCode,
				Header:     rec.Header().Clone(),
				Body:       rec.body.Bytes(),
				ETag:       rec.Header().Get("ETag"),
			}

			c.Put(key, entry)

			w.Header().Set("X-Cache", "MISS")
		})
	}
}

// shouldBypassCache returns true if the Cache-Control header value contains
// directives that prohibit caching.
func shouldBypassCache(cacheControl string) bool {
	if cacheControl == "" {
		return false
	}
	cc := strings.ToLower(cacheControl)
	return strings.Contains(cc, "no-cache") ||
		strings.Contains(cc, "no-store") ||
		strings.Contains(cc, "private")
}

// matchesETag reports whether the If-None-Match header value matches the given
// etag. It supports the wildcard "*" as well as a comma-separated list of tags.
func matchesETag(ifNoneMatch, etag string) bool {
	ifNoneMatch = strings.TrimSpace(ifNoneMatch)
	if ifNoneMatch == "*" {
		return true
	}
	for _, candidate := range strings.Split(ifNoneMatch, ",") {
		candidate = strings.TrimSpace(candidate)
		if candidate == etag {
			return true
		}
	}
	return false
}

// writeEntry writes a cached [Entry] to the [http.ResponseWriter].
func writeEntry(w http.ResponseWriter, entry *Entry) {
	// Copy cached headers.
	for k, vals := range entry.Header {
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(entry.StatusCode)

	if len(entry.Body) > 0 {
		_, _ = w.Write(entry.Body)
	}
}

// responseRecorder wraps an [http.ResponseWriter] to capture the response
// status code and body for subsequent caching.
type responseRecorder struct {
	http.ResponseWriter
	statusCode    int
	body          *bytes.Buffer
	headerWritten bool
}

// WriteHeader captures the status code and forwards it to the underlying writer.
func (rec *responseRecorder) WriteHeader(code int) {
	if rec.headerWritten {
		return
	}
	rec.statusCode = code
	rec.headerWritten = true
	rec.ResponseWriter.WriteHeader(code)
}

// Write captures the body bytes and forwards them to the underlying writer.
func (rec *responseRecorder) Write(b []byte) (int, error) {
	if !rec.headerWritten {
		rec.WriteHeader(http.StatusOK)
	}
	rec.body.Write(b)
	return rec.ResponseWriter.Write(b)
}
