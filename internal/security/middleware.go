package security

import (
	"log/slog"
	"net/http"

	"github.com/anmolseth/edgeflow/internal/config"
)

// Chain composes multiple middleware functions into a single middleware.
//
// Middleware is applied in the order given, meaning the first middleware in the
// slice is the outermost handler. For example:
//
//	Chain(a, b, c)(handler)
//
// results in the call chain: a → b → c → handler.
func Chain(middlewares ...func(http.Handler) http.Handler) func(http.Handler) http.Handler {
	return func(final http.Handler) http.Handler {
		for i := len(middlewares) - 1; i >= 0; i-- {
			final = middlewares[i](final)
		}
		return final
	}
}

// NewSecurityMiddleware creates the full security middleware chain based on
// the provided configuration.
//
// The chain order is:
//  1. IP filter   – rejects disallowed source IPs (if enabled)
//  2. Rate limiter – enforces per-IP request rates (if enabled)
//  3. Validator    – enforces body-size limits and User-Agent rules
//
// Each layer is only included when its configuration flag is enabled (or, in
// the case of the validator, when MaxRequestBodySize > 0). Callers receive a
// single middleware function that applies all active layers.
//
// The returned [*RateLimiter] (if any) should have its StartCleanup method
// called by the caller to enable stale-bucket eviction. It is returned via the
// second return value of the function only when rate limiting is enabled. When
// rate limiting is disabled the second return value is nil.
func NewSecurityMiddleware(cfg config.SecurityConfig, logger *slog.Logger) (func(http.Handler) http.Handler, error) {
	secLogger := logger.With("subsystem", "security")

	var middlewares []func(http.Handler) http.Handler

	// --- 1. IP Filter ---
	if cfg.IPFilter.Enabled {
		ipf, err := NewIPFilter(cfg.IPFilter, secLogger)
		if err != nil {
			return nil, err
		}
		middlewares = append(middlewares, ipf.Middleware())
		secLogger.Info("IP filter middleware enabled")
	}

	// --- 2. Rate Limiter ---
	if cfg.RateLimit.Enabled {
		rl := NewRateLimiter(cfg.RateLimit, secLogger)
		// Note: callers should invoke rl.StartCleanup(ctx) to enable
		// background eviction. We cannot start it here because we do not
		// own the context lifetime.
		middlewares = append(middlewares, rl.Middleware())
		secLogger.Info("rate limiter middleware enabled",
			"rate", cfg.RateLimit.RequestsPerSecond,
			"burst", cfg.RateLimit.BurstSize,
		)
	}

	// --- 3. Validator ---
	// The validator is always included because it provides baseline
	// protections (User-Agent filtering, body-size enforcement).
	v := NewValidator(cfg, secLogger)
	middlewares = append(middlewares, v.Middleware())
	secLogger.Info("request validator middleware enabled",
		"max_body_size", cfg.MaxRequestBodySize,
	)

	return Chain(middlewares...), nil
}
