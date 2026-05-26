package admin

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/anmolseth/edgeflow/internal/observability"
)

// handleHealth responds with a simple JSON health check. It always returns
// 200 OK to indicate the admin server is reachable.
func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{
		"status": "healthy",
	})
}

// invalidateRequest is the JSON body accepted by handleCacheInvalidate.
type invalidateRequest struct {
	// Type is the invalidation strategy: "exact", "prefix", or "all".
	Type string `json:"type"`
	// Key is used when Type is "exact".
	Key string `json:"key,omitempty"`
	// Prefix is used when Type is "prefix".
	Prefix string `json:"prefix,omitempty"`
}

// handleCacheInvalidate removes entries from the cache based on the JSON body.
//
// Accepted payload:
//
//	{"type": "exact",  "key": "/api/v1/users"}
//	{"type": "prefix", "prefix": "/api/v1/"}
//	{"type": "all"}
func (s *Server) handleCacheInvalidate(w http.ResponseWriter, r *http.Request) {
	if s.cache == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error": "caching is disabled",
		})
		return
	}

	var req invalidateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": "invalid JSON: " + err.Error(),
		})
		return
	}

	var removed int
	switch req.Type {
	case "exact":
		if req.Key == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{
				"error": "key is required for exact invalidation",
			})
			return
		}
		if s.cache.Invalidate(req.Key) {
			removed = 1
		}

	case "prefix":
		if req.Prefix == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{
				"error": "prefix is required for prefix invalidation",
			})
			return
		}
		removed = s.cache.InvalidatePrefix(req.Prefix)

	case "all":
		removed = s.cache.InvalidatePrefix("")

	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": "type must be one of: exact, prefix, all",
		})
		return
	}

	s.logger.Info("cache invalidation",
		slog.String("type", req.Type),
		slog.String("key", req.Key),
		slog.String("prefix", req.Prefix),
		slog.Int("removed", removed),
	)

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"removed": removed,
	})
}

// handleCacheStats returns a JSON snapshot of cache statistics including hits,
// misses, entry count, size, and hit ratio.
func (s *Server) handleCacheStats(w http.ResponseWriter, _ *http.Request) {
	if s.cache == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error": "caching is disabled",
		})
		return
	}

	stats := s.cache.Stats()

	var hitRatio float64
	total := stats.Hits + stats.Misses
	if total > 0 {
		hitRatio = float64(stats.Hits) / float64(total)
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"hits":      stats.Hits,
		"misses":    stats.Misses,
		"entries":   stats.Entries,
		"size_bytes": stats.SizeBytes,
		"evictions": stats.Evictions,
		"hit_ratio": hitRatio,
	})
}

// handleTraces returns the most recent request traces as a JSON array. The
// optional query parameter "n" controls how many traces to return (default 50).
func (s *Server) handleTraces(w http.ResponseWriter, r *http.Request) {
	n := 50
	if v := r.URL.Query().Get("n"); v != "" {
		if parsed, err := strconv.Atoi(v); err == nil && parsed > 0 {
			n = parsed
		}
	}

	traces := s.tracer.Recent(n)
	if traces == nil {
		traces = make([]observability.Trace, 0) // Return empty JSON array rather than null.
	}

	writeJSON(w, http.StatusOK, traces)
}

// writeJSON encodes v as JSON and writes it to w with the appropriate
// Content-Type header and status code.
func writeJSON(w http.ResponseWriter, code int, v interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		// Best-effort: headers are already sent.
		_ = err
	}
}
