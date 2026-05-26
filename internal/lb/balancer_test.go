package lb

import (
	"net/url"
	"testing"
	"time"

	"github.com/anmolseth/edgeflow/internal/config"
)

// makeOrigins creates n healthy test origins with the given weights.
// If weights is nil every origin gets weight 1.
func makeOrigins(n int, weights []int) []*Origin {
	origins := make([]*Origin, n)
	for i := 0; i < n; i++ {
		w := 1
		if weights != nil && i < len(weights) {
			w = weights[i]
		}
		o := &Origin{
			Name:   originName(i),
			URL:    mustParseURL("http://origin" + originName(i) + ".test"),
			Weight: w,
		}
		o.SetHealthy(true)
		origins[i] = o
	}
	return origins
}

func originName(i int) string {
	return string(rune('A' + i))
}

func mustParseURL(raw string) *url.URL {
	u, err := url.Parse(raw)
	if err != nil {
		panic(err)
	}
	return u
}

// --------------------------------------------------------------------------
// Round-Robin tests
// --------------------------------------------------------------------------

func TestRoundRobin_DistributesEvenly(t *testing.T) {
	t.Parallel()

	origins := makeOrigins(3, nil)
	b := newRoundRobin(origins)

	counts := make(map[string]int)
	const total = 300
	for i := 0; i < total; i++ {
		o, err := b.Next()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		counts[o.Name]++
	}

	for _, o := range origins {
		got := counts[o.Name]
		want := total / len(origins)
		if got != want {
			t.Errorf("origin %s: got %d, want %d", o.Name, got, want)
		}
	}
}

func TestRoundRobin_SkipsUnhealthy(t *testing.T) {
	t.Parallel()

	origins := makeOrigins(3, nil)
	origins[1].SetHealthy(false)
	b := newRoundRobin(origins)

	for i := 0; i < 20; i++ {
		o, err := b.Next()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if o.Name == origins[1].Name {
			t.Fatalf("unhealthy origin %s was selected", origins[1].Name)
		}
	}
}

func TestRoundRobin_AllUnhealthy(t *testing.T) {
	t.Parallel()

	origins := makeOrigins(2, nil)
	for _, o := range origins {
		o.SetHealthy(false)
	}
	b := newRoundRobin(origins)

	_, err := b.Next()
	if err != ErrNoHealthyOrigins {
		t.Fatalf("expected ErrNoHealthyOrigins, got %v", err)
	}
}

// --------------------------------------------------------------------------
// Least-Connections tests
// --------------------------------------------------------------------------

func TestLeastConn_PicksLowest(t *testing.T) {
	t.Parallel()

	origins := makeOrigins(3, nil)
	// A has 5, B has 2, C has 10 → should pick B.
	origins[0].activeConns.Store(5)
	origins[1].activeConns.Store(2)
	origins[2].activeConns.Store(10)

	b := newLeastConn(origins)

	o, err := b.Next()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if o.Name != "B" {
		t.Errorf("expected B, got %s", o.Name)
	}
}

func TestLeastConn_SkipsUnhealthy(t *testing.T) {
	t.Parallel()

	origins := makeOrigins(3, nil)
	// B has the fewest but is unhealthy.
	origins[0].activeConns.Store(5)
	origins[1].activeConns.Store(0)
	origins[1].SetHealthy(false)
	origins[2].activeConns.Store(3)

	b := newLeastConn(origins)

	o, err := b.Next()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if o.Name == "B" {
		t.Error("unhealthy origin B was selected")
	}
	if o.Name != "C" {
		t.Errorf("expected C (3 conns), got %s", o.Name)
	}
}

func TestLeastConn_AllUnhealthy(t *testing.T) {
	t.Parallel()

	origins := makeOrigins(2, nil)
	for _, o := range origins {
		o.SetHealthy(false)
	}
	b := newLeastConn(origins)

	_, err := b.Next()
	if err != ErrNoHealthyOrigins {
		t.Fatalf("expected ErrNoHealthyOrigins, got %v", err)
	}
}

// --------------------------------------------------------------------------
// Weighted Round-Robin tests
// --------------------------------------------------------------------------

func TestWeightedRR_DistributesProportionally(t *testing.T) {
	t.Parallel()

	// A=5, B=3, C=2 → total weight 10
	origins := makeOrigins(3, []int{5, 3, 2})
	b := newWeightedRoundRobin(origins)

	counts := make(map[string]int)
	const total = 1000
	for i := 0; i < total; i++ {
		o, err := b.Next()
		if err != nil {
			t.Fatalf("unexpected error at iteration %d: %v", i, err)
		}
		counts[o.Name]++
	}

	// Check that each origin got roughly the right share.
	totalWeight := 5 + 3 + 2
	for _, o := range origins {
		got := counts[o.Name]
		want := (o.Weight * total) / totalWeight
		// Allow 15 % tolerance for the GCD algorithm's discrete rounding.
		tolerance := want * 15 / 100
		if tolerance < 5 {
			tolerance = 5
		}
		if got < want-tolerance || got > want+tolerance {
			t.Errorf("origin %s (weight %d): got %d, want ~%d (±%d)",
				o.Name, o.Weight, got, want, tolerance)
		}
	}
}

func TestWeightedRR_SkipsUnhealthy(t *testing.T) {
	t.Parallel()

	origins := makeOrigins(3, []int{5, 3, 2})
	origins[0].SetHealthy(false)
	b := newWeightedRoundRobin(origins)

	for i := 0; i < 50; i++ {
		o, err := b.Next()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if o.Name == "A" {
			t.Fatal("unhealthy origin A was selected")
		}
	}
}

func TestWeightedRR_AllUnhealthy(t *testing.T) {
	t.Parallel()

	origins := makeOrigins(2, []int{5, 3})
	for _, o := range origins {
		o.SetHealthy(false)
	}
	b := newWeightedRoundRobin(origins)

	_, err := b.Next()
	if err != ErrNoHealthyOrigins {
		t.Fatalf("expected ErrNoHealthyOrigins, got %v", err)
	}
}

// --------------------------------------------------------------------------
// NewBalancer factory tests
// --------------------------------------------------------------------------

func TestNewBalancer_UnknownStrategy(t *testing.T) {
	t.Parallel()

	origins := makeOrigins(1, nil)
	_, err := NewBalancer("magic", origins)
	if err == nil {
		t.Fatal("expected error for unknown strategy")
	}
}

func TestNewBalancer_NoOrigins(t *testing.T) {
	t.Parallel()

	_, err := NewBalancer("round_robin", nil)
	if err == nil {
		t.Fatal("expected error when no origins are provided")
	}
}

func TestNewBalancer_ValidStrategies(t *testing.T) {
	t.Parallel()

	strategies := []string{"round_robin", "least_connections", "weighted"}
	origins := makeOrigins(2, nil)
	for _, s := range strategies {
		b, err := NewBalancer(s, origins)
		if err != nil {
			t.Errorf("strategy %q: unexpected error: %v", s, err)
		}
		if b == nil {
			t.Errorf("strategy %q: returned nil balancer", s)
		}
	}
}

// --------------------------------------------------------------------------
// Origin helper tests
// --------------------------------------------------------------------------

func TestOrigin_ConnectionTracking(t *testing.T) {
	t.Parallel()

	o := &Origin{Name: "test", URL: mustParseURL("http://test.local")}
	o.SetHealthy(true)

	if got := o.ActiveConns(); got != 0 {
		t.Fatalf("expected 0 active conns, got %d", got)
	}

	o.IncrConns()
	o.IncrConns()
	if got := o.ActiveConns(); got != 2 {
		t.Fatalf("expected 2 active conns, got %d", got)
	}

	o.DecrConns()
	if got := o.ActiveConns(); got != 1 {
		t.Fatalf("expected 1 active conn, got %d", got)
	}

	// Decrement past zero should floor at zero.
	o.DecrConns()
	o.DecrConns()
	if got := o.ActiveConns(); got != 0 {
		t.Fatalf("expected 0 active conns after over-decrement, got %d", got)
	}
}

func TestOrigin_HasCapacity(t *testing.T) {
	t.Parallel()

	o := &Origin{Name: "test", URL: mustParseURL("http://test.local"), MaxConnections: 2}
	o.SetHealthy(true)

	if !o.HasCapacity() {
		t.Fatal("expected capacity at 0 connections")
	}

	o.IncrConns()
	o.IncrConns()
	if o.HasCapacity() {
		t.Fatal("expected no capacity at max connections")
	}

	// Unlimited.
	o2 := &Origin{Name: "unlimited", URL: mustParseURL("http://test.local"), MaxConnections: 0}
	o2.activeConns.Store(999)
	if !o2.HasCapacity() {
		t.Fatal("unlimited origin should always have capacity")
	}
}

func TestOrigin_HealthState(t *testing.T) {
	t.Parallel()

	o := &Origin{Name: "test", URL: mustParseURL("http://test.local")}
	// Default zero value of atomic.Bool is false.
	if o.IsHealthy() {
		t.Fatal("expected unhealthy by default (zero value)")
	}

	o.SetHealthy(true)
	if !o.IsHealthy() {
		t.Fatal("expected healthy after SetHealthy(true)")
	}

	o.SetHealthy(false)
	if o.IsHealthy() {
		t.Fatal("expected unhealthy after SetHealthy(false)")
	}
}

// --------------------------------------------------------------------------
// HealthyOrigins / Origins interface tests
// --------------------------------------------------------------------------

func TestBalancer_OriginsAndHealthyOrigins(t *testing.T) {
	t.Parallel()

	origins := makeOrigins(4, nil)
	origins[1].SetHealthy(false)
	origins[3].SetHealthy(false)

	strategies := []string{"round_robin", "least_connections", "weighted"}
	for _, s := range strategies {
		b, err := NewBalancer(s, origins)
		if err != nil {
			t.Fatalf("strategy %q: %v", s, err)
		}

		if got := len(b.Origins()); got != 4 {
			t.Errorf("strategy %q: Origins() = %d, want 4", s, got)
		}
		if got := len(b.HealthyOrigins()); got != 2 {
			t.Errorf("strategy %q: HealthyOrigins() = %d, want 2", s, got)
		}
	}
}

// --------------------------------------------------------------------------
// Circuit Breaker tests
// --------------------------------------------------------------------------

func TestCircuitBreaker_ClosedToOpen(t *testing.T) {
	t.Parallel()

	cb := NewCircuitBreaker(3, 100*time.Millisecond)

	if cb.State() != StateClosed {
		t.Fatal("expected initial state to be Closed")
	}
	if !cb.Allow() {
		t.Fatal("expected Allow() == true when Closed")
	}

	// Record failures up to threshold.
	cb.RecordFailure()
	cb.RecordFailure()
	if cb.State() != StateClosed {
		t.Fatal("should still be Closed after 2 failures")
	}

	cb.RecordFailure() // third failure -> open
	if cb.State() != StateOpen {
		t.Fatal("expected Open after 3 failures")
	}
	if cb.Allow() {
		t.Fatal("expected Allow() == false when Open")
	}
}

func TestCircuitBreaker_OpenToHalfOpen(t *testing.T) {
	t.Parallel()

	cb := NewCircuitBreaker(1, 50*time.Millisecond)
	cb.RecordFailure() // -> open

	if cb.State() != StateOpen {
		t.Fatal("expected Open")
	}

	// Wait for recovery timeout.
	time.Sleep(60 * time.Millisecond)

	if !cb.Allow() {
		t.Fatal("expected Allow() == true after recovery timeout (half-open)")
	}
	if cb.State() != StateHalfOpen {
		t.Fatalf("expected HalfOpen, got %s", cb.State())
	}
}

func TestCircuitBreaker_HalfOpenSuccess(t *testing.T) {
	t.Parallel()

	cb := NewCircuitBreaker(1, 50*time.Millisecond)
	cb.RecordFailure() // -> open
	time.Sleep(60 * time.Millisecond)

	cb.Allow() // triggers half-open
	cb.RecordSuccess()

	if cb.State() != StateClosed {
		t.Fatalf("expected Closed after half-open success, got %s", cb.State())
	}
}

func TestCircuitBreaker_HalfOpenFailure(t *testing.T) {
	t.Parallel()

	cb := NewCircuitBreaker(1, 50*time.Millisecond)
	cb.RecordFailure() // -> open
	time.Sleep(60 * time.Millisecond)

	cb.Allow() // triggers half-open
	cb.RecordFailure()

	if cb.State() != StateOpen {
		t.Fatalf("expected Open after half-open failure, got %s", cb.State())
	}
}

func TestCircuitBreaker_Reset(t *testing.T) {
	t.Parallel()

	cb := NewCircuitBreaker(1, time.Minute)
	cb.RecordFailure()
	if cb.State() != StateOpen {
		t.Fatal("expected Open")
	}

	cb.Reset()
	if cb.State() != StateClosed {
		t.Fatal("expected Closed after Reset")
	}
	if !cb.Allow() {
		t.Fatal("expected Allow() == true after Reset")
	}
}

func TestCircuitBreaker_SuccessResetsClosed(t *testing.T) {
	t.Parallel()

	cb := NewCircuitBreaker(3, time.Minute)
	cb.RecordFailure()
	cb.RecordFailure()
	// 2 failures, not yet open.
	cb.RecordSuccess()
	// Failure count should be reset, so 3 more failures needed.
	cb.RecordFailure()
	cb.RecordFailure()
	if cb.State() != StateClosed {
		t.Fatal("expected Closed — success should have reset failure count")
	}
	cb.RecordFailure()
	if cb.State() != StateOpen {
		t.Fatal("expected Open after 3rd failure post-reset")
	}
}

func TestCircuitBreaker_HalfOpenLimitsProbes(t *testing.T) {
	t.Parallel()

	cb := NewCircuitBreaker(1, 50*time.Millisecond)
	cb.halfOpenMax = 2
	cb.RecordFailure() // -> open
	time.Sleep(60 * time.Millisecond)

	// First two should be allowed (halfOpenMax = 2).
	if !cb.Allow() {
		t.Fatal("first half-open probe should be allowed")
	}
	if !cb.Allow() {
		t.Fatal("second half-open probe should be allowed")
	}
	// Third should be rejected.
	if cb.Allow() {
		t.Fatal("third half-open probe should be rejected")
	}
}

// --------------------------------------------------------------------------
// NewOriginFromConfig tests
// --------------------------------------------------------------------------

func TestNewOriginFromConfig_Valid(t *testing.T) {
	t.Parallel()

	o, err := NewOriginFromConfig(testOriginConfig("api", "https://api.example.com", 5, 100))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if o.Name != "api" {
		t.Errorf("name = %q, want %q", o.Name, "api")
	}
	if o.Weight != 5 {
		t.Errorf("weight = %d, want 5", o.Weight)
	}
	if !o.IsHealthy() {
		t.Error("new origin should be healthy")
	}
}

func TestNewOriginFromConfig_InvalidURL(t *testing.T) {
	t.Parallel()

	_, err := NewOriginFromConfig(testOriginConfig("bad", "://missing-scheme", 1, 0))
	if err == nil {
		t.Fatal("expected error for invalid URL")
	}
}

func TestNewOriginFromConfig_DefaultWeight(t *testing.T) {
	t.Parallel()

	o, err := NewOriginFromConfig(testOriginConfig("api", "https://api.example.com", 0, 0))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if o.Weight != 1 {
		t.Errorf("weight = %d, want 1 (default)", o.Weight)
	}
}

// --------------------------------------------------------------------------
// helpers
// --------------------------------------------------------------------------

func testOriginConfig(name, rawURL string, weight, maxConns int) config.OriginConfig {
	return config.OriginConfig{
		Name:           name,
		URL:            rawURL,
		Weight:         weight,
		MaxConnections: maxConns,
	}
}
