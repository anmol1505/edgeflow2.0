// Package security provides request-level security middleware for EdgeFlow.
//
// It includes per-IP token-bucket rate limiting, IP-based allow/block list
// filtering, request body validation, and a composable middleware chain that
// wires everything together in the correct order.
package security

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/anmolseth/edgeflow/internal/config"
)

// bucket holds the token state for a single client IP.
type bucket struct {
	tokens    float64
	lastCheck time.Time
}

// RateLimiter implements per-IP token-bucket rate limiting.
//
// Each unique client IP receives its own bucket that refills at a steady rate
// of [RateLimiter.rate] tokens per second up to a maximum of
// [RateLimiter.burst] tokens. Every request consumes one token. When no tokens
// remain the request is rejected with 429 Too Many Requests.
//
// Stale buckets (IPs not seen for 10 minutes) are evicted by a background
// goroutine started via [RateLimiter.StartCleanup].
type RateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*bucket
	rate    float64       // tokens per second
	burst   int           // max tokens (burst size)
	cleanup time.Duration // how often to run the cleanup sweep
	logger  *slog.Logger
}

// NewRateLimiter creates a RateLimiter from the given configuration.
//
// The rate is derived from [config.RateLimitConfig.RequestsPerSecond] and burst
// from [config.RateLimitConfig.BurstSize]. If BurstSize is zero it defaults to
// RequestsPerSecond.
func NewRateLimiter(cfg config.RateLimitConfig, logger *slog.Logger) *RateLimiter {
	burst := cfg.BurstSize
	if burst == 0 {
		burst = cfg.RequestsPerSecond
	}

	return &RateLimiter{
		buckets: make(map[string]*bucket),
		rate:    float64(cfg.RequestsPerSecond),
		burst:   burst,
		cleanup: 30 * time.Second,
		logger:  logger.With("component", "ratelimiter"),
	}
}

// Allow reports whether a request from ip should be permitted.
//
// It refills the bucket based on elapsed time since the last check, then
// attempts to consume one token. Allow is safe for concurrent use.
func (rl *RateLimiter) Allow(ip string) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	now := time.Now()

	b, ok := rl.buckets[ip]
	if !ok {
		// First request from this IP – give a full bucket.
		rl.buckets[ip] = &bucket{
			tokens:    float64(rl.burst) - 1, // consume one token immediately
			lastCheck: now,
		}
		return true
	}

	// Refill tokens based on elapsed time.
	elapsed := now.Sub(b.lastCheck).Seconds()
	b.tokens += elapsed * rl.rate
	if b.tokens > float64(rl.burst) {
		b.tokens = float64(rl.burst)
	}
	b.lastCheck = now

	if b.tokens < 1 {
		return false
	}

	b.tokens--
	return true
}

// remaining returns the current token count for ip without consuming a token.
// The caller must hold rl.mu.
func (rl *RateLimiter) remaining(ip string) int {
	b, ok := rl.buckets[ip]
	if !ok {
		return rl.burst
	}

	now := time.Now()
	elapsed := now.Sub(b.lastCheck).Seconds()
	tokens := b.tokens + elapsed*rl.rate
	if tokens > float64(rl.burst) {
		tokens = float64(rl.burst)
	}

	return int(math.Floor(tokens))
}

// StartCleanup launches a background goroutine that periodically evicts stale
// buckets. A bucket is considered stale when the IP has not been seen for
// 10 minutes. The goroutine exits when ctx is cancelled.
func (rl *RateLimiter) StartCleanup(ctx context.Context) {
	const staleDuration = 10 * time.Minute

	go func() {
		ticker := time.NewTicker(rl.cleanup)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				rl.logger.Info("rate limiter cleanup goroutine stopped")
				return
			case <-ticker.C:
				rl.mu.Lock()
				now := time.Now()
				evicted := 0
				for ip, b := range rl.buckets {
					if now.Sub(b.lastCheck) > staleDuration {
						delete(rl.buckets, ip)
						evicted++
					}
				}
				rl.mu.Unlock()

				if evicted > 0 {
					rl.logger.Debug("evicted stale rate-limit buckets",
						"evicted", evicted,
					)
				}
			}
		}
	}()
}

// Middleware returns an [http.Handler] middleware that enforces the rate limit.
//
// On every request it extracts the client IP via [extractClientIP], checks the
// bucket, and sets the following response headers:
//
//   - X-RateLimit-Limit: the burst size
//   - X-RateLimit-Remaining: approximate remaining tokens
//   - X-RateLimit-Reset: Unix timestamp when the bucket will be fully refilled
//
// If the limit is exceeded the middleware responds with 429 Too Many Requests
// and a JSON body of the form {"error": "...", "status": 429}.
func (rl *RateLimiter) Middleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ip := extractClientIP(r)

			allowed := rl.Allow(ip)

			// Compute header values while holding the lock.
			rl.mu.Lock()
			rem := rl.remaining(ip)
			resetSeconds := 0.0
			if rem < rl.burst {
				resetSeconds = float64(rl.burst-rem) / rl.rate
			}
			rl.mu.Unlock()

			resetTime := time.Now().Add(time.Duration(resetSeconds * float64(time.Second)))

			w.Header().Set("X-RateLimit-Limit", strconv.Itoa(rl.burst))
			w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(rem))
			w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(resetTime.Unix(), 10))

			if !allowed {
				rl.logger.Warn("rate limit exceeded",
					"ip", ip,
					"path", r.URL.Path,
				)
				writeJSONError(w, "rate limit exceeded", http.StatusTooManyRequests)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

// writeJSONError writes a JSON error response with the given message and
// HTTP status code. The response body has the form:
//
//	{"error": "<message>", "status": <code>}
func writeJSONError(w http.ResponseWriter, message string, code int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)

	resp := struct {
		Error  string `json:"error"`
		Status int    `json:"status"`
	}{
		Error:  message,
		Status: code,
	}

	if err := json.NewEncoder(w).Encode(resp); err != nil {
		// Best-effort; headers are already sent.
		_ = fmt.Errorf("security: failed to encode JSON error response: %w", err)
	}
}
