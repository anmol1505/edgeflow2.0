package lb

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/anmolseth/edgeflow/internal/config"
)

// HealthChecker performs both active and passive health checking on a set of
// origins. Active checks periodically send HTTP GET requests to each origin's
// health-check endpoint. Passive checks are driven by request outcome reports
// from the proxy layer.
//
// An origin is marked unhealthy after UnhealthyThreshold consecutive failures,
// and is restored after HealthyThreshold consecutive successes.
type HealthChecker struct {
	origins   []*Origin
	cfg       config.HealthCheckConfig
	client    *http.Client
	logger    *slog.Logger
	failures  map[string]int // origin name -> consecutive failure count
	successes map[string]int // origin name -> consecutive success count
	mu        sync.Mutex
	stopCh    chan struct{}
	stopped   chan struct{}
}

// NewHealthChecker creates a HealthChecker that monitors the given origins
// according to the provided configuration.
func NewHealthChecker(origins []*Origin, cfg config.HealthCheckConfig, logger *slog.Logger) *HealthChecker {
	if logger == nil {
		logger = slog.Default()
	}

	failures := make(map[string]int, len(origins))
	successes := make(map[string]int, len(origins))
	for _, o := range origins {
		failures[o.Name] = 0
		successes[o.Name] = 0
	}

	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}

	return &HealthChecker{
		origins:   origins,
		cfg:       cfg,
		client:    &http.Client{Timeout: timeout},
		logger:    logger.With("component", "health_checker"),
		failures:  failures,
		successes: successes,
		stopCh:    make(chan struct{}),
		stopped:   make(chan struct{}),
	}
}

// Start begins periodic active health checks. It blocks until ctx is
// cancelled or Stop is called. Callers should typically launch this in a
// separate goroutine.
func (hc *HealthChecker) Start(ctx context.Context) {
	defer close(hc.stopped)

	interval := hc.cfg.Interval
	if interval <= 0 {
		interval = 10 * time.Second
	}

	hc.logger.Info("starting health checker",
		"interval", interval,
		"path", hc.cfg.Path,
		"unhealthy_threshold", hc.cfg.UnhealthyThreshold,
		"healthy_threshold", hc.cfg.HealthyThreshold,
	)

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	// Run an initial check immediately.
	hc.checkAll(ctx)

	for {
		select {
		case <-ctx.Done():
			hc.logger.Info("health checker stopped: context cancelled")
			return
		case <-hc.stopCh:
			hc.logger.Info("health checker stopped")
			return
		case <-ticker.C:
			hc.checkAll(ctx)
		}
	}
}

// Stop signals the health checker to shut down. It is safe to call multiple
// times. Stop blocks until the background goroutine exits.
func (hc *HealthChecker) Stop() {
	select {
	case <-hc.stopCh:
		// Already stopped.
	default:
		close(hc.stopCh)
	}
	<-hc.stopped
}

// ReportFailure records a passive health-check failure for the given origin.
// This is called by the proxy layer when an upstream request fails.
func (hc *HealthChecker) ReportFailure(origin *Origin) {
	hc.mu.Lock()
	defer hc.mu.Unlock()

	hc.successes[origin.Name] = 0
	hc.failures[origin.Name]++

	threshold := hc.cfg.UnhealthyThreshold
	if threshold <= 0 {
		threshold = 3
	}

	if hc.failures[origin.Name] >= threshold && origin.IsHealthy() {
		origin.SetHealthy(false)
		hc.logger.Warn("origin marked unhealthy (passive check)",
			"origin", origin.Name,
			"consecutive_failures", hc.failures[origin.Name],
		)
	}
}

// ReportSuccess records a passive health-check success for the given origin.
// This is called by the proxy layer when an upstream request succeeds.
func (hc *HealthChecker) ReportSuccess(origin *Origin) {
	hc.mu.Lock()
	defer hc.mu.Unlock()

	hc.failures[origin.Name] = 0
	hc.successes[origin.Name]++

	threshold := hc.cfg.HealthyThreshold
	if threshold <= 0 {
		threshold = 2
	}

	if hc.successes[origin.Name] >= threshold && !origin.IsHealthy() {
		origin.SetHealthy(true)
		hc.logger.Info("origin marked healthy (passive check)",
			"origin", origin.Name,
			"consecutive_successes", hc.successes[origin.Name],
		)
	}
}

// checkAll performs a single active health-check round across every origin.
func (hc *HealthChecker) checkAll(ctx context.Context) {
	for _, o := range hc.origins {
		// Respect context cancellation between checks.
		select {
		case <-ctx.Done():
			return
		default:
		}

		if err := hc.checkOrigin(ctx, o); err != nil {
			hc.ReportFailure(o)
			hc.logger.Debug("active health check failed",
				"origin", o.Name,
				"error", err,
			)
		} else {
			hc.ReportSuccess(o)
			hc.logger.Debug("active health check passed", "origin", o.Name)
		}
	}
}

// checkOrigin sends an HTTP GET to the origin's health-check endpoint and
// returns an error if the check fails.
func (hc *HealthChecker) checkOrigin(ctx context.Context, origin *Origin) error {
	path := hc.cfg.Path
	if path == "" {
		path = "/health"
	}

	checkURL := origin.URL.JoinPath(path).String()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, checkURL, nil)
	if err != nil {
		return fmt.Errorf("creating request: %w", err)
	}
	req.Header.Set("User-Agent", "EdgeFlow-HealthCheck/1.0")

	resp, err := hc.client.Do(req)
	if err != nil {
		return fmt.Errorf("executing request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		return fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	return nil
}
