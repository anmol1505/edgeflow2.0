// Package admin provides the EdgeFlow administration HTTP server.
//
// The admin server runs on a separate port from the main proxy and exposes
// operational endpoints: health checks, Prometheus metrics, request traces,
// and cache management. It is intended for internal use by operators and
// monitoring systems — it should not be exposed to untrusted clients.
package admin

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/anmolseth/edgeflow/internal/cache"
	"github.com/anmolseth/edgeflow/internal/config"
	"github.com/anmolseth/edgeflow/internal/observability"
)

// Server runs the admin/management HTTP server on a separate port.
//
// It provides the following routes:
//   - GET  /health                — liveness/readiness probe
//   - GET  /metrics               — Prometheus metrics scrape endpoint
//   - GET  /admin/traces          — recent request traces (JSON)
//   - POST /admin/cache/invalidate — invalidate cache entries
//   - GET  /admin/cache/stats     — cache statistics (JSON)
type Server struct {
	cfg     config.AdminConfig
	cache   cache.Cache // may be nil when caching is disabled
	metrics *observability.Metrics
	tracer  *observability.Tracer
	logger  *slog.Logger
	server  *http.Server
}

// New creates a new admin Server. The cache parameter may be nil when caching
// is disabled; cache-related endpoints will return appropriate messages.
func New(
	cfg config.AdminConfig,
	c cache.Cache,
	m *observability.Metrics,
	t *observability.Tracer,
	logger *slog.Logger,
) *Server {
	s := &Server{
		cfg:     cfg,
		cache:   c,
		metrics: m,
		tracer:  t,
		logger:  logger.With("component", "admin"),
	}

	mux := http.NewServeMux()

	mux.HandleFunc("GET /health", s.handleHealth)
	mux.Handle("GET /metrics", promhttp.Handler())
	mux.HandleFunc("GET /admin/traces", s.handleTraces)
	mux.HandleFunc("POST /admin/cache/invalidate", s.handleCacheInvalidate)
	mux.HandleFunc("GET /admin/cache/stats", s.handleCacheStats)

	addr := fmt.Sprintf(":%d", cfg.Port)
	s.server = &http.Server{
		Addr:         addr,
		Handler:      mux,
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
		IdleTimeout:  60 * time.Second,
		ErrorLog:     slog.NewLogLogger(logger.Handler(), slog.LevelError),
	}

	return s
}

// Start begins listening on the configured admin port. It blocks until the
// server exits. Callers typically run this in a separate goroutine.
func (s *Server) Start() error {
	s.logger.Info("admin server starting",
		slog.String("addr", s.server.Addr),
	)
	if err := s.server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return fmt.Errorf("admin server: %w", err)
	}
	return nil
}

// Shutdown gracefully stops the admin server, waiting for in-flight requests
// to complete or until the context deadline is reached.
func (s *Server) Shutdown(ctx context.Context) error {
	s.logger.Info("admin server shutting down")
	return s.server.Shutdown(ctx)
}
