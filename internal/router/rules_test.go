package router

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
)

// newTestLogger returns a silent logger suitable for unit tests.
func newTestLogger() *slog.Logger {
	return slog.Default()
}

func TestExactHostMatch(t *testing.T) {
	t.Parallel()

	rules := []Rule{
		{Host: "api.example.com", Backend: "api-backend", Priority: 10},
	}
	rt := New(rules, newTestLogger())

	r := httptest.NewRequest(http.MethodGet, "http://api.example.com/v1/users", nil)
	rule, ok := rt.Match(r)
	if !ok {
		t.Fatal("expected match for exact host")
	}
	if rule.Backend != "api-backend" {
		t.Fatalf("got backend %q, want %q", rule.Backend, "api-backend")
	}
}

func TestExactHostNoMatch(t *testing.T) {
	t.Parallel()

	rules := []Rule{
		{Host: "api.example.com", Backend: "api-backend", Priority: 10},
	}
	rt := New(rules, newTestLogger())

	r := httptest.NewRequest(http.MethodGet, "http://other.example.com/", nil)
	_, ok := rt.Match(r)
	if ok {
		t.Fatal("expected no match for different host")
	}
}

func TestWildcardHostMatch(t *testing.T) {
	t.Parallel()

	rules := []Rule{
		{Host: "*.example.com", Backend: "wildcard-backend", Priority: 5},
	}
	rt := New(rules, newTestLogger())

	tests := []struct {
		host  string
		match bool
	}{
		{"app.example.com", true},
		{"deep.sub.example.com", true},
		{"example.com", false},        // wildcard requires at least one subdomain
		{"notexample.com", false},
		{"other.example.org", false},
	}

	for _, tt := range tests {
		t.Run(tt.host, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "http://"+tt.host+"/", nil)
			_, ok := rt.Match(r)
			if ok != tt.match {
				t.Fatalf("host %q: got match=%v, want %v", tt.host, ok, tt.match)
			}
		})
	}
}

func TestPathPrefixMatch(t *testing.T) {
	t.Parallel()

	rules := []Rule{
		{PathPrefix: "/api/v1/", Backend: "api-v1", Priority: 10},
		{PathPrefix: "/api/v2/", Backend: "api-v2", Priority: 10},
		{Backend: "default", Priority: 1}, // catch-all
	}
	rt := New(rules, newTestLogger())

	tests := []struct {
		path    string
		backend string
	}{
		{"/api/v1/users", "api-v1"},
		{"/api/v2/products", "api-v2"},
		{"/other", "default"},
		{"/", "default"},
	}

	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "http://localhost"+tt.path, nil)
			rule, ok := rt.Match(r)
			if !ok {
				t.Fatalf("expected match for path %q", tt.path)
			}
			if rule.Backend != tt.backend {
				t.Fatalf("path %q: got backend %q, want %q", tt.path, rule.Backend, tt.backend)
			}
		})
	}
}

func TestPriorityOrdering(t *testing.T) {
	t.Parallel()

	rules := []Rule{
		{PathPrefix: "/api/", Backend: "low-priority", Priority: 1},
		{PathPrefix: "/api/", Backend: "high-priority", Priority: 100},
		{PathPrefix: "/api/", Backend: "mid-priority", Priority: 50},
	}
	rt := New(rules, newTestLogger())

	r := httptest.NewRequest(http.MethodGet, "http://localhost/api/test", nil)
	rule, ok := rt.Match(r)
	if !ok {
		t.Fatal("expected match")
	}
	if rule.Backend != "high-priority" {
		t.Fatalf("got backend %q, want %q (highest priority)", rule.Backend, "high-priority")
	}

	// Verify the internal order.
	sorted := rt.Rules()
	if sorted[0].Priority != 100 {
		t.Fatalf("first rule priority=%d, want 100", sorted[0].Priority)
	}
	if sorted[1].Priority != 50 {
		t.Fatalf("second rule priority=%d, want 50", sorted[1].Priority)
	}
	if sorted[2].Priority != 1 {
		t.Fatalf("third rule priority=%d, want 1", sorted[2].Priority)
	}
}

func TestNoMatchReturnsFalse(t *testing.T) {
	t.Parallel()

	rules := []Rule{
		{Host: "api.example.com", PathPrefix: "/api/", Backend: "api", Priority: 10},
	}
	rt := New(rules, newTestLogger())

	r := httptest.NewRequest(http.MethodGet, "http://other.host/other/path", nil)
	_, ok := rt.Match(r)
	if ok {
		t.Fatal("expected no match")
	}
}

func TestMethodFiltering(t *testing.T) {
	t.Parallel()

	rules := []Rule{
		{Methods: []string{"GET", "HEAD"}, Backend: "read-only", Priority: 10},
		{Methods: []string{"POST", "PUT"}, Backend: "write", Priority: 10},
	}
	rt := New(rules, newTestLogger())

	tests := []struct {
		method  string
		backend string
	}{
		{"GET", "read-only"},
		{"HEAD", "read-only"},
		{"POST", "write"},
		{"PUT", "write"},
	}

	for _, tt := range tests {
		t.Run(tt.method, func(t *testing.T) {
			r := httptest.NewRequest(tt.method, "http://localhost/", nil)
			rule, ok := rt.Match(r)
			if !ok {
				t.Fatalf("expected match for method %q", tt.method)
			}
			if rule.Backend != tt.backend {
				t.Fatalf("method %q: got backend %q, want %q", tt.method, rule.Backend, tt.backend)
			}
		})
	}

	// DELETE should not match either rule.
	r := httptest.NewRequest(http.MethodDelete, "http://localhost/", nil)
	_, ok := rt.Match(r)
	if ok {
		t.Fatal("expected no match for DELETE")
	}
}

func TestEmptyMethodsMatchAll(t *testing.T) {
	t.Parallel()

	rules := []Rule{
		{Backend: "catch-all", Priority: 1},
	}
	rt := New(rules, newTestLogger())

	for _, method := range []string{"GET", "POST", "PUT", "DELETE", "PATCH", "OPTIONS"} {
		r := httptest.NewRequest(method, "http://localhost/", nil)
		_, ok := rt.Match(r)
		if !ok {
			t.Fatalf("expected match for method %q with empty Methods", method)
		}
	}
}

func TestMiddlewareSetsContext(t *testing.T) {
	t.Parallel()

	rules := []Rule{
		{PathPrefix: "/api/", Backend: "api-backend", Priority: 10},
	}
	rt := New(rules, newTestLogger())

	var capturedRule *Rule
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedRule = MatchedRule(r.Context())
		w.WriteHeader(http.StatusOK)
	})

	handler := rt.Middleware()(inner)

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "http://localhost/api/users", nil)
	handler.ServeHTTP(w, r)

	if capturedRule == nil {
		t.Fatal("expected matched rule in context")
	}
	if capturedRule.Backend != "api-backend" {
		t.Fatalf("got backend %q, want %q", capturedRule.Backend, "api-backend")
	}
}

func TestMiddlewareNoMatchPassesThrough(t *testing.T) {
	t.Parallel()

	rules := []Rule{
		{Host: "api.example.com", Backend: "api", Priority: 10},
	}
	rt := New(rules, newTestLogger())

	called := false
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		if rule := MatchedRule(r.Context()); rule != nil {
			t.Fatal("expected nil matched rule for non-matching request")
		}
		w.WriteHeader(http.StatusOK)
	})

	handler := rt.Middleware()(inner)

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "http://other.host/", nil)
	handler.ServeHTTP(w, r)

	if !called {
		t.Fatal("inner handler was not called")
	}
}

func TestHostWithPort(t *testing.T) {
	t.Parallel()

	rules := []Rule{
		{Host: "api.example.com", Backend: "api", Priority: 10},
	}
	rt := New(rules, newTestLogger())

	r := httptest.NewRequest(http.MethodGet, "http://api.example.com:8080/test", nil)
	rule, ok := rt.Match(r)
	if !ok {
		t.Fatal("expected match for host with port")
	}
	if rule.Backend != "api" {
		t.Fatalf("got backend %q, want %q", rule.Backend, "api")
	}
}

func TestCaseInsensitiveHostMatch(t *testing.T) {
	t.Parallel()

	rules := []Rule{
		{Host: "API.Example.COM", Backend: "api", Priority: 10},
	}
	rt := New(rules, newTestLogger())

	r := httptest.NewRequest(http.MethodGet, "http://api.example.com/", nil)
	_, ok := rt.Match(r)
	if !ok {
		t.Fatal("expected case-insensitive host match")
	}
}

func TestCaseInsensitiveMethodMatch(t *testing.T) {
	t.Parallel()

	rules := []Rule{
		{Methods: []string{"get"}, Backend: "api", Priority: 10},
	}
	rt := New(rules, newTestLogger())

	r := httptest.NewRequest("GET", "http://localhost/", nil)
	_, ok := rt.Match(r)
	if !ok {
		t.Fatal("expected case-insensitive method match")
	}
}

func TestCombinedHostPathMethod(t *testing.T) {
	t.Parallel()

	rules := []Rule{
		{
			Host:       "api.example.com",
			PathPrefix: "/v2/",
			Methods:    []string{"POST"},
			Backend:    "api-v2-write",
			Priority:   100,
		},
		{
			Host:       "api.example.com",
			PathPrefix: "/v2/",
			Backend:    "api-v2-read",
			Priority:   50,
		},
	}
	rt := New(rules, newTestLogger())

	// POST should match the high-priority write rule.
	r1 := httptest.NewRequest(http.MethodPost, "http://api.example.com/v2/items", nil)
	rule1, ok := rt.Match(r1)
	if !ok {
		t.Fatal("expected match for POST")
	}
	if rule1.Backend != "api-v2-write" {
		t.Fatalf("got %q, want %q", rule1.Backend, "api-v2-write")
	}

	// GET should skip the POST-only rule and hit the read rule.
	r2 := httptest.NewRequest(http.MethodGet, "http://api.example.com/v2/items", nil)
	rule2, ok := rt.Match(r2)
	if !ok {
		t.Fatal("expected match for GET")
	}
	if rule2.Backend != "api-v2-read" {
		t.Fatalf("got %q, want %q", rule2.Backend, "api-v2-read")
	}
}
