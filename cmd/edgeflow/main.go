// EdgeFlow is a high-performance, configurable edge reverse-proxy.
//
// This is the main entry point. It loads configuration, initialises the
// proxy pipeline (including load balancing, caching, and security), and starts
// the HTTP server with graceful shutdown support.
//
// Usage:
//
//	edgeflow -config configs/edgeflow.yaml
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/anmolseth/edgeflow/internal/admin"
	"github.com/anmolseth/edgeflow/internal/cache"
	"github.com/anmolseth/edgeflow/internal/config"
	"github.com/anmolseth/edgeflow/internal/observability"
	"github.com/anmolseth/edgeflow/internal/proxy"
	"github.com/anmolseth/edgeflow/internal/security"
)

// Build-time variables set via -ldflags.
var (
	version   = "dev"
	buildTime = "unknown"
)

func main() {
	os.Exit(run())
}

// run contains the actual application logic, returning an exit code so that
// deferred functions execute before the process exits.
func run() int {
	// ── Flags ────────────────────────────────────────────────────────────
	configPath := flag.String("config", "configs/edgeflow.yaml",
		"Path to the EdgeFlow YAML configuration file")
	showVersion := flag.Bool("version", false, "Print version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Printf("EdgeFlow %s (built %s)\n", version, buildTime)
		return 0
	}

	// ── Configuration ───────────────────────────────────────────────────
	cfg, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}

	// ── Logger ──────────────────────────────────────────────────────────
	logger, _ := observability.NewLogger(cfg.Logging)

	// Set the proxy version so it shows up in response headers and health.
	proxy.Version = version

	// ── Startup Banner ──────────────────────────────────────────────────
	logger.Info("starting EdgeFlow",
		slog.String("version", version),
		slog.String("build_time", buildTime),
		slog.String("host", cfg.Server.Host),
		slog.Int("port", cfg.Server.Port),
		slog.Int("origins", len(cfg.Origins)),
		slog.String("lb_strategy", cfg.LoadBalancer.Strategy),
		slog.String("log_level", cfg.Logging.Level),
	)

	for i, o := range cfg.Origins {
		logger.Info("registered origin",
			slog.Int("index", i),
			slog.String("name", o.Name),
			slog.String("url", o.URL),
			slog.Int("weight", o.Weight),
		)
	}

	// ── Graceful Shutdown Context ───────────────────────────────────────
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// ── Cache ───────────────────────────────────────────────────────────
	var responseCache cache.Cache
	if cfg.Cache.Enabled {
		responseCache = cache.New(cfg.Cache, logger)
		logger.Info("response cache enabled",
			slog.Int("max_entries", cfg.Cache.MaxEntries),
			slog.Int("max_memory_mb", cfg.Cache.MaxMemoryMB),
		)
	}

	// ── Security ────────────────────────────────────────────────────────
	var securityMiddleware func(http.Handler) http.Handler
	if cfg.Security.RateLimit.Enabled || cfg.Security.IPFilter.Enabled || cfg.Security.MaxRequestBodySize > 0 {
		secMW, err := security.NewSecurityMiddleware(cfg.Security, logger)
		if err != nil {
			logger.Error("failed to create security middleware",
				slog.String("error", err.Error()))
			return 1
		}
		securityMiddleware = secMW
		logger.Info("security middleware initialised")

		// Start rate limiter cleanup goroutine if rate limiting is enabled.
		if cfg.Security.RateLimit.Enabled {
			rl := security.NewRateLimiter(cfg.Security.RateLimit, logger)
			rl.StartCleanup(ctx)
			logger.Info("rate limiter cleanup goroutine started")
		}
	}

	// ── Proxy ───────────────────────────────────────────────────────────
	p, err := proxy.New(cfg, logger)
	if err != nil {
		logger.Error("failed to create proxy", slog.String("error", err.Error()))
		return 1
	}

	// Start the health checker in the background if enabled.
	go p.Start(ctx)

	handler := proxy.NewHandler(p, logger, responseCache, securityMiddleware)

	// ── HTTP Server ─────────────────────────────────────────────────────
	addr := fmt.Sprintf("%s:%d", cfg.Server.Host, cfg.Server.Port)
	srv := &http.Server{
		Addr:         addr,
		Handler:      handler,
		ReadTimeout:  cfg.Server.ReadTimeout,
		WriteTimeout: cfg.Server.WriteTimeout,
		IdleTimeout:  cfg.Server.IdleTimeout,
		ErrorLog:     slog.NewLogLogger(logger.Handler(), slog.LevelError),
	}

	// ── Observability ──────────────────────────────────────────────────
	metrics := observability.NewMetrics("edgeflow")
	if err := metrics.Register(prometheus.DefaultRegisterer); err != nil {
		logger.Error("failed to register metrics", slog.String("error", err.Error()))
		return 1
	}
	logger.Info("Prometheus metrics registered")

	tracer := observability.NewTracer(1000, logger)

	// ── Admin Server ────────────────────────────────────────────────────
	var adminSrv *admin.Server
	if cfg.Admin.Enabled {
		adminSrv = admin.New(cfg.Admin, responseCache, metrics, tracer, logger)
		go func() {
			if err := adminSrv.Start(); err != nil {
				logger.Error("admin server error", slog.String("error", err.Error()))
			}
		}()
		logger.Info("admin server started", slog.Int("port", cfg.Admin.Port))
	}

	// ── Graceful Shutdown ───────────────────────────────────────────────
	// Listen for termination signals.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	// Start the server in a goroutine.
	errCh := make(chan error, 1)
	go func() {
		logger.Info("HTTP server listening", slog.String("addr", addr))
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- fmt.Errorf("http server: %w", err)
		}
		close(errCh)
	}()

	// Block until we receive a signal or the server fails.
	select {
	case sig := <-sigCh:
		logger.Info("received shutdown signal", slog.String("signal", sig.String()))
	case err := <-errCh:
		if err != nil {
			logger.Error("server error", slog.String("error", err.Error()))
			return 1
		}
	case <-ctx.Done():
	}

	// Cancel the context to stop background goroutines (health checker,
	// rate limiter cleanup, etc.).
	cancel()

	// Stop the proxy's background processes (health checker).
	p.Stop()

	// Give in-flight requests time to complete.
	const shutdownTimeout = 30 * time.Second
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer shutdownCancel()

	logger.Info("shutting down HTTP server",
		slog.Duration("timeout", shutdownTimeout))

	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Error("shutdown error", slog.String("error", err.Error()))
		return 1
	}

	// Shut down the admin server if running.
	if adminSrv != nil {
		if err := adminSrv.Shutdown(shutdownCtx); err != nil {
			logger.Error("admin shutdown error", slog.String("error", err.Error()))
		}
	}

	logger.Info("EdgeFlow stopped gracefully")
	return 0
}
