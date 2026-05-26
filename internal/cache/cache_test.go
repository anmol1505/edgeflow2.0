package cache

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/anmolseth/edgeflow/internal/config"
)

// testLogger returns a no-op logger suitable for tests.
func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
}

// testCache creates a small cache for testing purposes.
func testCache(maxEntries int, maxMemoryMB int) Cache {
	return New(config.CacheConfig{
		Enabled:              true,
		MaxEntries:           maxEntries,
		MaxMemoryMB:          maxMemoryMB,
		DefaultTTL:           5 * time.Minute,
		StaleWhileRevalidate: 30 * time.Second,
	}, testLogger())
}

func TestPutAndGet(t *testing.T) {
	c := testCache(100, 10)

	entry := &Entry{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       []byte(`{"ok":true}`),
		TTL:        1 * time.Minute,
	}

	c.Put("test-key", entry)

	got, ok := c.Get("test-key")
	if !ok {
		t.Fatal("expected cache hit, got miss")
	}
	if got.StatusCode != http.StatusOK {
		t.Errorf("StatusCode = %d, want %d", got.StatusCode, http.StatusOK)
	}
	if string(got.Body) != `{"ok":true}` {
		t.Errorf("Body = %q, want %q", string(got.Body), `{"ok":true}`)
	}
	if got.Header.Get("Content-Type") != "application/json" {
		t.Errorf("Content-Type = %q, want %q", got.Header.Get("Content-Type"), "application/json")
	}
}

func TestGetMiss(t *testing.T) {
	c := testCache(100, 10)

	_, ok := c.Get("nonexistent")
	if ok {
		t.Fatal("expected cache miss for nonexistent key")
	}
}

func TestTTLExpiry(t *testing.T) {
	c := testCache(100, 10)

	entry := &Entry{
		StatusCode: http.StatusOK,
		Body:       []byte("data"),
		CreatedAt:  time.Now().Add(-10 * time.Minute), // created 10 minutes ago
		TTL:        1 * time.Minute,                   // expired 9 minutes ago
	}
	c.Put("expired", entry)

	_, ok := c.Get("expired")
	if ok {
		t.Fatal("expected expired entry to be evicted on access")
	}
}

func TestLRUEvictionByMaxEntries(t *testing.T) {
	c := testCache(3, 100) // max 3 entries

	for i := 0; i < 5; i++ {
		c.Put(fmt.Sprintf("key-%d", i), &Entry{
			StatusCode: http.StatusOK,
			Body:       []byte(fmt.Sprintf("body-%d", i)),
			TTL:        10 * time.Minute,
		})
	}

	if c.Len() != 3 {
		t.Errorf("Len() = %d, want 3", c.Len())
	}

	// The first two entries should have been evicted.
	for _, key := range []string{"key-0", "key-1"} {
		if _, ok := c.Get(key); ok {
			t.Errorf("expected %s to be evicted", key)
		}
	}

	// The last three entries should still be present.
	for _, key := range []string{"key-2", "key-3", "key-4"} {
		if _, ok := c.Get(key); !ok {
			t.Errorf("expected %s to be present", key)
		}
	}
}

func TestLRUEvictionByMemory(t *testing.T) {
	// 1 MB max memory.
	c := testCache(1000, 1)

	bigBody := make([]byte, 400*1024) // 400 KB each

	c.Put("a", &Entry{StatusCode: 200, Body: bigBody, TTL: 10 * time.Minute})
	c.Put("b", &Entry{StatusCode: 200, Body: bigBody, TTL: 10 * time.Minute})

	// 800 KB total — both fit.
	if c.Len() != 2 {
		t.Fatalf("Len() = %d, want 2", c.Len())
	}

	// Adding a third pushes us to 1200 KB > 1 MB limit.
	c.Put("c", &Entry{StatusCode: 200, Body: bigBody, TTL: 10 * time.Minute})

	if c.Len() > 2 {
		t.Errorf("Len() = %d, expected at most 2 after memory eviction", c.Len())
	}

	// "a" should have been evicted as the least-recently-used.
	if _, ok := c.Get("a"); ok {
		t.Error("expected 'a' to be evicted due to memory limit")
	}
}

func TestInvalidateExact(t *testing.T) {
	c := testCache(100, 10)

	c.Put("to-remove", &Entry{StatusCode: 200, Body: []byte("x"), TTL: 10 * time.Minute})
	c.Put("to-keep", &Entry{StatusCode: 200, Body: []byte("y"), TTL: 10 * time.Minute})

	removed := c.Invalidate("to-remove")
	if !removed {
		t.Error("expected Invalidate to return true for existing key")
	}
	if _, ok := c.Get("to-remove"); ok {
		t.Error("expected 'to-remove' to be gone")
	}
	if _, ok := c.Get("to-keep"); !ok {
		t.Error("expected 'to-keep' to still exist")
	}
}

func TestInvalidatePrefix(t *testing.T) {
	c := testCache(100, 10)

	c.Put("api:/users", &Entry{StatusCode: 200, Body: []byte("u"), TTL: 10 * time.Minute})
	c.Put("api:/orders", &Entry{StatusCode: 200, Body: []byte("o"), TTL: 10 * time.Minute})
	c.Put("web:/home", &Entry{StatusCode: 200, Body: []byte("h"), TTL: 10 * time.Minute})

	n := c.InvalidatePrefix("api:")
	if n != 2 {
		t.Errorf("InvalidatePrefix returned %d, want 2", n)
	}
	if c.Len() != 1 {
		t.Errorf("Len() = %d, want 1 after prefix invalidation", c.Len())
	}
	if _, ok := c.Get("web:/home"); !ok {
		t.Error("expected 'web:/home' to survive prefix invalidation")
	}
}

func TestGenerateKey_Normalised(t *testing.T) {
	r1 := &http.Request{
		Method: http.MethodGet,
		Host:   "Example.COM",
		URL:    &url.URL{Path: "/api/users/", RawQuery: "b=2&a=1"},
	}
	r2 := &http.Request{
		Method: http.MethodGet,
		Host:   "example.com",
		URL:    &url.URL{Path: "/api/users", RawQuery: "a=1&b=2"},
	}

	k1 := GenerateKey(r1)
	k2 := GenerateKey(r2)

	if k1 != k2 {
		t.Errorf("expected normalised keys to match:\n  k1 = %s\n  k2 = %s", k1, k2)
	}
}

func TestGenerateKey_Deterministic(t *testing.T) {
	r := &http.Request{
		Method: http.MethodGet,
		Host:   "example.com",
		URL:    &url.URL{Path: "/path", RawQuery: "z=3&a=1&m=2"},
	}

	k1 := GenerateKey(r)
	k2 := GenerateKey(r)

	if k1 != k2 {
		t.Errorf("expected deterministic keys:\n  k1 = %s\n  k2 = %s", k1, k2)
	}
}

func TestGenerateKeyWithOptions_ExcludeParams(t *testing.T) {
	r := &http.Request{
		Method: http.MethodGet,
		Host:   "example.com",
		URL:    &url.URL{Path: "/page", RawQuery: "id=1&utm_source=twitter&utm_medium=social"},
	}

	opts := KeyOptions{
		IncludeQueryParams: true,
		ExcludeParams:      []string{"utm_source", "utm_medium"},
	}

	key := GenerateKeyWithOptions(r, opts)

	// Key should contain id but not utm params.
	if key != "GET:example.com:/page?id=1" {
		t.Errorf("unexpected key: %s", key)
	}
}

func TestGenerateKeyWithOptions_IncludeHeaders(t *testing.T) {
	r := &http.Request{
		Method: http.MethodGet,
		Host:   "example.com",
		URL:    &url.URL{Path: "/data"},
		Header: http.Header{"Accept-Encoding": {"gzip"}},
	}

	opts := KeyOptions{
		IncludeQueryParams: true,
		IncludeHeaders:     []string{"Accept-Encoding"},
	}

	key := GenerateKeyWithOptions(r, opts)

	want := "GET:example.com:/data#accept-encoding=gzip"
	if key != want {
		t.Errorf("key = %q, want %q", key, want)
	}
}

func TestStatsTracking(t *testing.T) {
	c := testCache(100, 10)

	c.Put("k1", &Entry{StatusCode: 200, Body: []byte("v1"), TTL: 10 * time.Minute})
	c.Put("k2", &Entry{StatusCode: 200, Body: []byte("v2"), TTL: 10 * time.Minute})

	// Two hits.
	c.Get("k1")
	c.Get("k2")

	// One miss.
	c.Get("k3")

	s := c.Stats()
	if s.Hits != 2 {
		t.Errorf("Hits = %d, want 2", s.Hits)
	}
	if s.Misses != 1 {
		t.Errorf("Misses = %d, want 1", s.Misses)
	}
	if s.Entries != 2 {
		t.Errorf("Entries = %d, want 2", s.Entries)
	}
}

func TestStatsEvictionCounter(t *testing.T) {
	c := testCache(2, 10)

	c.Put("a", &Entry{StatusCode: 200, Body: []byte("a"), TTL: 10 * time.Minute})
	c.Put("b", &Entry{StatusCode: 200, Body: []byte("b"), TTL: 10 * time.Minute})
	c.Put("c", &Entry{StatusCode: 200, Body: []byte("c"), TTL: 10 * time.Minute}) // evicts "a"

	s := c.Stats()
	if s.Evictions != 1 {
		t.Errorf("Evictions = %d, want 1", s.Evictions)
	}
}

func TestConcurrentAccess(t *testing.T) {
	c := testCache(1000, 10)

	var wg sync.WaitGroup
	const goroutines = 50
	const opsPerGoroutine = 100

	wg.Add(goroutines)
	for g := 0; g < goroutines; g++ {
		go func(id int) {
			defer wg.Done()
			for i := 0; i < opsPerGoroutine; i++ {
				key := fmt.Sprintf("g%d-k%d", id, i)
				c.Put(key, &Entry{
					StatusCode: 200,
					Body:       []byte(key),
					TTL:        10 * time.Minute,
				})
				c.Get(key)
				c.Invalidate(key)
			}
		}(g)
	}

	wg.Wait()

	// Verify cache is in a consistent state — no panics or data races.
	s := c.Stats()
	t.Logf("after concurrent test: entries=%d, hits=%d, misses=%d", s.Entries, s.Hits, s.Misses)
}

func TestEntryIsExpired(t *testing.T) {
	e := &Entry{
		CreatedAt: time.Now().Add(-5 * time.Minute),
		TTL:       1 * time.Minute,
	}
	if !e.IsExpired() {
		t.Error("expected entry to be expired")
	}

	e2 := &Entry{
		CreatedAt: time.Now(),
		TTL:       10 * time.Minute,
	}
	if e2.IsExpired() {
		t.Error("expected entry to be fresh")
	}
}

func TestEntryIsStale(t *testing.T) {
	// Entry expired 30s ago with a 60s stale window → stale but serveable.
	e := &Entry{
		CreatedAt: time.Now().Add(-90 * time.Second),
		TTL:       60 * time.Second,
	}
	if !e.IsStale(60 * time.Second) {
		t.Error("expected entry to be stale within the stale window")
	}

	// Entry expired 2 minutes ago with a 60s stale window → fully expired.
	e2 := &Entry{
		CreatedAt: time.Now().Add(-3 * time.Minute),
		TTL:       60 * time.Second,
	}
	if e2.IsStale(60 * time.Second) {
		t.Error("expected entry to be past the stale window")
	}
}

func TestPutReplaceExisting(t *testing.T) {
	c := testCache(100, 10)

	c.Put("k", &Entry{StatusCode: 200, Body: []byte("old"), TTL: 10 * time.Minute})
	c.Put("k", &Entry{StatusCode: 201, Body: []byte("new"), TTL: 10 * time.Minute})

	got, ok := c.Get("k")
	if !ok {
		t.Fatal("expected cache hit after replacement")
	}
	if got.StatusCode != 201 {
		t.Errorf("StatusCode = %d, want 201", got.StatusCode)
	}
	if string(got.Body) != "new" {
		t.Errorf("Body = %q, want %q", string(got.Body), "new")
	}
	if c.Len() != 1 {
		t.Errorf("Len() = %d, want 1 after replacement", c.Len())
	}
}

func TestSizeTracking(t *testing.T) {
	c := testCache(100, 10)

	c.Put("a", &Entry{StatusCode: 200, Body: make([]byte, 100), TTL: 10 * time.Minute})
	c.Put("b", &Entry{StatusCode: 200, Body: make([]byte, 200), TTL: 10 * time.Minute})

	if c.Size() != 300 {
		t.Errorf("Size() = %d, want 300", c.Size())
	}

	c.Invalidate("a")

	if c.Size() != 200 {
		t.Errorf("Size() = %d after invalidation, want 200", c.Size())
	}
}

// TestLRUList exercises the doubly-linked list independently.
func TestLRUList(t *testing.T) {
	l := newLRUList()

	n1 := l.PushFront("a")
	n2 := l.PushFront("b")
	_ = l.PushFront("c")

	if l.Len() != 3 {
		t.Fatalf("Len() = %d, want 3", l.Len())
	}

	// Remove back should return "a" (least recently used).
	if key := l.RemoveBack(); key != "a" {
		t.Errorf("RemoveBack() = %q, want %q", key, "a")
	}

	// Move "b" to front, then remove back should return "c".
	l.MoveToFront(n2)
	if key := l.RemoveBack(); key != "c" {
		t.Errorf("RemoveBack() = %q, want %q", key, "c")
	}

	// Only n1's key "a" was already removed; n2 "b" remains.
	_ = n1 // suppress unused warning
	if l.Len() != 1 {
		t.Errorf("Len() = %d, want 1", l.Len())
	}
}
