package security

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/anmolseth/edgeflow/internal/config"
)

// testLogger returns a silent logger suitable for unit tests.
func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// okHandler is a trivial handler that always responds 200 OK.
var okHandler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"ok":true}`))
})

// jsonErrorResponse is the expected error payload structure.
type jsonErrorResponse struct {
	Error  string `json:"error"`
	Status int    `json:"status"`
}

// -------------------------------------------------------------------------
// Rate Limiter Tests
// -------------------------------------------------------------------------

func TestRateLimiter_AllowUpToBurst(t *testing.T) {
	t.Parallel()

	rl := NewRateLimiter(config.RateLimitConfig{
		Enabled:           true,
		RequestsPerSecond: 10,
		BurstSize:         5,
	}, testLogger())

	ip := "10.0.0.1"
	for i := 0; i < 5; i++ {
		if !rl.Allow(ip) {
			t.Fatalf("request %d should have been allowed (within burst)", i+1)
		}
	}

	if rl.Allow(ip) {
		t.Fatal("request 6 should have been denied (burst exhausted)")
	}
}

func TestRateLimiter_RefillsOverTime(t *testing.T) {
	t.Parallel()

	rl := NewRateLimiter(config.RateLimitConfig{
		Enabled:           true,
		RequestsPerSecond: 100,
		BurstSize:         2,
	}, testLogger())

	ip := "10.0.0.2"

	// Exhaust the burst.
	for i := 0; i < 2; i++ {
		if !rl.Allow(ip) {
			t.Fatalf("request %d should have been allowed", i+1)
		}
	}
	if rl.Allow(ip) {
		t.Fatal("burst should be exhausted")
	}

	// Simulate time passing by directly manipulating the bucket.
	rl.mu.Lock()
	rl.buckets[ip].lastCheck = time.Now().Add(-50 * time.Millisecond) // 100 rps → 5 tokens in 50ms
	rl.mu.Unlock()

	if !rl.Allow(ip) {
		t.Fatal("request should have been allowed after token refill")
	}
}

func TestRateLimiter_Middleware_429(t *testing.T) {
	t.Parallel()

	rl := NewRateLimiter(config.RateLimitConfig{
		Enabled:           true,
		RequestsPerSecond: 10,
		BurstSize:         1,
	}, testLogger())

	handler := rl.Middleware()(okHandler)

	// First request succeeds.
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "10.0.0.3:1234"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	// Second request should be rate-limited.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %d", rec.Code)
	}

	// Verify JSON error body.
	var errResp jsonErrorResponse
	if err := json.NewDecoder(rec.Body).Decode(&errResp); err != nil {
		t.Fatalf("failed to decode JSON error response: %v", err)
	}
	if errResp.Status != http.StatusTooManyRequests {
		t.Fatalf("expected status 429 in body, got %d", errResp.Status)
	}
}

func TestRateLimiter_ResponseHeaders(t *testing.T) {
	t.Parallel()

	rl := NewRateLimiter(config.RateLimitConfig{
		Enabled:           true,
		RequestsPerSecond: 10,
		BurstSize:         5,
	}, testLogger())

	handler := rl.Middleware()(okHandler)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "10.0.0.4:1234"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	for _, header := range []string{"X-RateLimit-Limit", "X-RateLimit-Remaining", "X-RateLimit-Reset"} {
		if rec.Header().Get(header) == "" {
			t.Errorf("expected header %s to be set", header)
		}
	}
}

func TestRateLimiter_StartCleanup(t *testing.T) {
	t.Parallel()

	rl := NewRateLimiter(config.RateLimitConfig{
		Enabled:           true,
		RequestsPerSecond: 10,
		BurstSize:         5,
	}, testLogger())
	rl.cleanup = 10 * time.Millisecond // speed up for tests

	// Seed a bucket with an old timestamp.
	rl.mu.Lock()
	rl.buckets["stale-ip"] = &bucket{
		tokens:    5,
		lastCheck: time.Now().Add(-20 * time.Minute),
	}
	rl.mu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rl.StartCleanup(ctx)

	// Wait for at least one cleanup cycle.
	time.Sleep(50 * time.Millisecond)

	rl.mu.Lock()
	_, exists := rl.buckets["stale-ip"]
	rl.mu.Unlock()

	if exists {
		t.Fatal("stale bucket should have been evicted by cleanup goroutine")
	}
}

// -------------------------------------------------------------------------
// IP Filter Tests
// -------------------------------------------------------------------------

func TestIPFilter_BlocklistBlocks(t *testing.T) {
	t.Parallel()

	f, err := NewIPFilter(config.IPFilterConfig{
		Enabled:   true,
		Blocklist: []string{"10.0.0.0/24"},
	}, testLogger())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if f.IsAllowed("10.0.0.5") {
		t.Fatal("10.0.0.5 should be blocked by 10.0.0.0/24")
	}
	if !f.IsAllowed("192.168.1.1") {
		t.Fatal("192.168.1.1 should be allowed (not in blocklist)")
	}
}

func TestIPFilter_AllowlistOnly(t *testing.T) {
	t.Parallel()

	f, err := NewIPFilter(config.IPFilterConfig{
		Enabled:   true,
		Allowlist: []string{"192.168.1.0/24"},
	}, testLogger())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !f.IsAllowed("192.168.1.100") {
		t.Fatal("192.168.1.100 should be allowed (in allowlist)")
	}
	if f.IsAllowed("10.0.0.1") {
		t.Fatal("10.0.0.1 should be blocked (not in allowlist)")
	}
}

func TestIPFilter_CIDRMatching(t *testing.T) {
	t.Parallel()

	f, err := NewIPFilter(config.IPFilterConfig{
		Enabled:   true,
		Blocklist: []string{"172.16.0.0/12"},
	}, testLogger())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	tests := []struct {
		ip      string
		allowed bool
	}{
		{"172.16.0.1", false},
		{"172.31.255.254", false},
		{"172.32.0.1", true},
		{"192.168.0.1", true},
	}

	for _, tt := range tests {
		if got := f.IsAllowed(tt.ip); got != tt.allowed {
			t.Errorf("IsAllowed(%q) = %v, want %v", tt.ip, got, tt.allowed)
		}
	}
}

func TestIPFilter_BareIPParsing(t *testing.T) {
	t.Parallel()

	f, err := NewIPFilter(config.IPFilterConfig{
		Enabled:   true,
		Blocklist: []string{"10.0.0.5"},
	}, testLogger())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if f.IsAllowed("10.0.0.5") {
		t.Fatal("bare IP 10.0.0.5 should be blocked")
	}
	if !f.IsAllowed("10.0.0.6") {
		t.Fatal("10.0.0.6 should be allowed")
	}
}

func TestIPFilter_Middleware_403(t *testing.T) {
	t.Parallel()

	f, err := NewIPFilter(config.IPFilterConfig{
		Enabled:   true,
		Blocklist: []string{"10.0.0.0/8"},
	}, testLogger())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	handler := f.Middleware()(okHandler)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "10.1.2.3:5678"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d", rec.Code)
	}

	var errResp jsonErrorResponse
	if err := json.NewDecoder(rec.Body).Decode(&errResp); err != nil {
		t.Fatalf("failed to decode JSON error: %v", err)
	}
	if errResp.Status != http.StatusForbidden {
		t.Fatalf("expected status 403 in body, got %d", errResp.Status)
	}
}

func TestIPFilter_DynamicAddRemove(t *testing.T) {
	t.Parallel()

	f, err := NewIPFilter(config.IPFilterConfig{Enabled: true}, testLogger())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Initially everything is allowed.
	if !f.IsAllowed("10.0.0.1") {
		t.Fatal("should be allowed before blocklist entry")
	}

	if err := f.AddToBlocklist("10.0.0.1/32"); err != nil {
		t.Fatalf("AddToBlocklist: %v", err)
	}
	if f.IsAllowed("10.0.0.1") {
		t.Fatal("should be blocked after AddToBlocklist")
	}

	f.RemoveFromBlocklist("10.0.0.1/32")
	if !f.IsAllowed("10.0.0.1") {
		t.Fatal("should be allowed after RemoveFromBlocklist")
	}
}

func TestIPFilter_InvalidCIDR(t *testing.T) {
	t.Parallel()

	_, err := NewIPFilter(config.IPFilterConfig{
		Enabled:   true,
		Blocklist: []string{"not-a-cidr"},
	}, testLogger())
	if err == nil {
		t.Fatal("expected error for invalid CIDR, got nil")
	}
}

// -------------------------------------------------------------------------
// Validator Tests
// -------------------------------------------------------------------------

func TestValidator_RejectsOversizedBody(t *testing.T) {
	t.Parallel()

	v := NewValidator(config.SecurityConfig{
		MaxRequestBodySize: 10, // 10 bytes
	}, testLogger())

	handler := v.Middleware()(okHandler)

	body := bytes.NewReader(make([]byte, 100))
	req := httptest.NewRequest(http.MethodPost, "/", body)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("Content-Length", "100")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413, got %d", rec.Code)
	}

	var errResp jsonErrorResponse
	if err := json.NewDecoder(rec.Body).Decode(&errResp); err != nil {
		t.Fatalf("failed to decode JSON error: %v", err)
	}
	if errResp.Status != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected status 413 in body, got %d", errResp.Status)
	}
}

func TestValidator_AllowsBodyWithinLimit(t *testing.T) {
	t.Parallel()

	v := NewValidator(config.SecurityConfig{
		MaxRequestBodySize: 1024,
	}, testLogger())

	handler := v.Middleware()(okHandler)

	body := bytes.NewReader(make([]byte, 100))
	req := httptest.NewRequest(http.MethodPost, "/", body)
	req.RemoteAddr = "127.0.0.1:1234"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
}

func TestValidator_BlocksBadUserAgent(t *testing.T) {
	t.Parallel()

	v := NewValidator(config.SecurityConfig{
		MaxRequestBodySize: 1024,
	}, testLogger())

	handler := v.Middleware()(okHandler)

	for _, ua := range []string{"sqlmap/1.0", "Nikto/2.1", "Mozilla/5.0 DirBuster"} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = "127.0.0.1:1234"
		req.Header.Set("User-Agent", ua)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusForbidden {
			t.Errorf("User-Agent %q: expected 403, got %d", ua, rec.Code)
		}
	}
}

func TestValidator_AllowsNormalUserAgent(t *testing.T) {
	t.Parallel()

	v := NewValidator(config.SecurityConfig{
		MaxRequestBodySize: 1024,
	}, testLogger())

	handler := v.Middleware()(okHandler)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; Googlebot/2.1)")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for normal user-agent, got %d", rec.Code)
	}
}

// -------------------------------------------------------------------------
// Middleware Chain Tests
// -------------------------------------------------------------------------

func TestChain_ComposesCorrectly(t *testing.T) {
	t.Parallel()

	var order []string

	m1 := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			order = append(order, "m1")
			next.ServeHTTP(w, r)
		})
	}
	m2 := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			order = append(order, "m2")
			next.ServeHTTP(w, r)
		})
	}
	m3 := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			order = append(order, "m3")
			next.ServeHTTP(w, r)
		})
	}

	handler := Chain(m1, m2, m3)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		order = append(order, "handler")
	}))

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	expected := "m1,m2,m3,handler"
	got := strings.Join(order, ",")
	if got != expected {
		t.Fatalf("middleware chain order: got %q, want %q", got, expected)
	}
}

func TestNewSecurityMiddleware_IntegrationEnabled(t *testing.T) {
	t.Parallel()

	cfg := config.SecurityConfig{
		RateLimit: config.RateLimitConfig{
			Enabled:           true,
			RequestsPerSecond: 100,
			BurstSize:         10,
		},
		IPFilter: config.IPFilterConfig{
			Enabled:   true,
			Blocklist: []string{"10.0.0.0/8"},
		},
		MaxRequestBodySize: 1024,
	}

	mw, err := NewSecurityMiddleware(cfg, testLogger())
	if err != nil {
		t.Fatalf("NewSecurityMiddleware: %v", err)
	}

	handler := mw(okHandler)

	// Allowed request.
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "192.168.1.1:1234"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for allowed IP, got %d", rec.Code)
	}

	// Blocked IP.
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "10.1.2.3:1234"
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for blocked IP, got %d", rec.Code)
	}
}

func TestNewSecurityMiddleware_AllDisabled(t *testing.T) {
	t.Parallel()

	cfg := config.SecurityConfig{
		RateLimit: config.RateLimitConfig{Enabled: false},
		IPFilter:  config.IPFilterConfig{Enabled: false},
	}

	mw, err := NewSecurityMiddleware(cfg, testLogger())
	if err != nil {
		t.Fatalf("NewSecurityMiddleware: %v", err)
	}

	handler := mw(okHandler)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "10.0.0.1:1234"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 when all security is disabled, got %d", rec.Code)
	}
}

// -------------------------------------------------------------------------
// extractClientIP Tests
// -------------------------------------------------------------------------

func TestExtractClientIP_XRealIP(t *testing.T) {
	t.Parallel()

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("X-Real-IP", "203.0.113.5")
	req.RemoteAddr = "192.168.1.1:9999"

	got := extractClientIP(req)
	if got != "203.0.113.5" {
		t.Fatalf("expected 203.0.113.5, got %s", got)
	}
}

func TestExtractClientIP_XForwardedFor(t *testing.T) {
	t.Parallel()

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("X-Forwarded-For", "203.0.113.10, 70.1.2.3")
	req.RemoteAddr = "192.168.1.1:9999"

	got := extractClientIP(req)
	if got != "203.0.113.10" {
		t.Fatalf("expected 203.0.113.10, got %s", got)
	}
}

func TestExtractClientIP_RemoteAddr(t *testing.T) {
	t.Parallel()

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "192.168.1.1:9999"

	got := extractClientIP(req)
	if got != "192.168.1.1" {
		t.Fatalf("expected 192.168.1.1, got %s", got)
	}
}

// -------------------------------------------------------------------------
// JSON Error Response Format
// -------------------------------------------------------------------------

func TestWriteJSONError_Format(t *testing.T) {
	t.Parallel()

	rec := httptest.NewRecorder()
	writeJSONError(rec, "test error", http.StatusTeapot)

	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("expected Content-Type application/json, got %s", ct)
	}
	if rec.Code != http.StatusTeapot {
		t.Fatalf("expected status %d, got %d", http.StatusTeapot, rec.Code)
	}

	var resp jsonErrorResponse
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("failed to decode JSON: %v", err)
	}
	if resp.Error != "test error" {
		t.Fatalf("expected error 'test error', got %q", resp.Error)
	}
	if resp.Status != http.StatusTeapot {
		t.Fatalf("expected status %d in body, got %d", http.StatusTeapot, resp.Status)
	}
}
