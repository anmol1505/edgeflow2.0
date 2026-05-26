// Package cache provides an in-memory HTTP response cache for EdgeFlow.
//
// The cache stores complete HTTP responses (status, headers, body) keyed by a
// normalised request key. It supports TTL-based expiry, LRU eviction (by entry
// count and total memory consumption), stale-while-revalidate semantics, and
// prefix-based invalidation. All operations are safe for concurrent use.
package cache

import (
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/anmolseth/edgeflow/internal/config"
)

// Entry represents a cached HTTP response, including its metadata.
type Entry struct {
	// StatusCode is the HTTP status code of the cached response.
	StatusCode int

	// Header contains the HTTP response headers at the time of caching.
	Header http.Header

	// Body is the raw response body bytes.
	Body []byte

	// CreatedAt records when the entry was first stored.
	CreatedAt time.Time

	// TTL is the time-to-live for this entry. After CreatedAt + TTL the
	// entry is considered expired and will not be served.
	TTL time.Duration

	// ETag is the entity tag associated with this response, used for
	// conditional request handling (If-None-Match).
	ETag string

	// Size is the approximate memory footprint of this entry in bytes,
	// dominated by len(Body).
	Size int64
}

// IsExpired reports whether the entry's TTL has elapsed.
func (e *Entry) IsExpired() bool {
	if e.TTL <= 0 {
		return false
	}
	return time.Since(e.CreatedAt) > e.TTL
}

// IsStale reports whether the entry is expired but still within the
// stale-while-revalidate grace window. If staleWindow is zero the
// entry is never considered stale (only fresh or expired).
func (e *Entry) IsStale(staleWindow time.Duration) bool {
	if staleWindow <= 0 {
		return false
	}
	age := time.Since(e.CreatedAt)
	return age > e.TTL && age <= e.TTL+staleWindow
}

// Stats holds aggregate cache statistics. All counters are monotonically
// increasing except Entries and SizeBytes which reflect current state.
type Stats struct {
	// Hits is the total number of cache hits.
	Hits uint64
	// Misses is the total number of cache misses.
	Misses uint64
	// Entries is the current number of entries in the cache.
	Entries int
	// SizeBytes is the current total body-size of all cached entries.
	SizeBytes int64
	// Evictions is the total number of entries evicted by the LRU policy.
	Evictions uint64
}

// Cache defines the interface for cache operations.
//
// Implementations must be safe for concurrent use by multiple goroutines.
type Cache interface {
	// Get retrieves a cached entry by key. The second return value indicates
	// whether a non-expired entry was found.
	Get(key string) (*Entry, bool)

	// Put stores an entry in the cache, potentially evicting the
	// least-recently-used entry if capacity limits are exceeded.
	Put(key string, entry *Entry)

	// Invalidate removes a single entry by exact key. It returns true if the
	// key was present.
	Invalidate(key string) bool

	// InvalidatePrefix removes all entries whose keys start with prefix and
	// returns the number of entries removed.
	InvalidatePrefix(prefix string) int

	// Len returns the current number of entries in the cache.
	Len() int

	// Size returns the aggregate body-size (in bytes) of all cached entries.
	Size() int64

	// Stats returns a snapshot of cache statistics.
	Stats() Stats
}

// memoryCache is the default, in-memory implementation of [Cache].
type memoryCache struct {
	mu sync.RWMutex

	// items maps cache keys to their entries.
	items map[string]*Entry

	// order tracks access recency for LRU eviction.
	order *lruList

	// nodes maps cache keys to their corresponding LRU list node for O(1) access.
	nodes map[string]*lruNode

	// maxEntries is the maximum number of entries allowed (0 = unlimited).
	maxEntries int

	// maxSizeBytes is the maximum aggregate body-size in bytes (0 = unlimited).
	maxSizeBytes int64

	// currentSize tracks the running total of body sizes.
	currentSize int64

	// defaultTTL is applied to entries that have a zero TTL.
	defaultTTL time.Duration

	// staleWhileRevalidate is the grace window for stale entries.
	staleWhileRevalidate time.Duration

	// hits, misses, evictions are atomic counters.
	hits      atomic.Uint64
	misses    atomic.Uint64
	evictions atomic.Uint64

	logger *slog.Logger
}

// New creates a new in-memory [Cache] configured by cfg.
//
// The cache enforces both an entry-count limit ([CacheConfig.MaxEntries]) and a
// memory limit ([CacheConfig.MaxMemoryMB]). When either limit is exceeded the
// least-recently-used entries are evicted. A logger is required for operational
// diagnostics.
func New(cfg config.CacheConfig, logger *slog.Logger) Cache {
	maxSizeBytes := int64(cfg.MaxMemoryMB) * 1024 * 1024

	c := &memoryCache{
		items:                make(map[string]*Entry),
		order:                newLRUList(),
		nodes:                make(map[string]*lruNode),
		maxEntries:           cfg.MaxEntries,
		maxSizeBytes:         maxSizeBytes,
		defaultTTL:           cfg.DefaultTTL,
		staleWhileRevalidate: cfg.StaleWhileRevalidate,
		logger:               logger,
	}

	logger.Info("cache initialised",
		slog.Int("max_entries", cfg.MaxEntries),
		slog.Int("max_memory_mb", cfg.MaxMemoryMB),
		slog.Duration("default_ttl", cfg.DefaultTTL),
		slog.Duration("stale_while_revalidate", cfg.StaleWhileRevalidate),
	)

	return c
}

// Get retrieves a cached entry. Expired entries are removed lazily on access.
// Stale entries (within the stale-while-revalidate window) are still returned
// so the caller can decide whether to trigger background revalidation.
func (c *memoryCache) Get(key string) (*Entry, bool) {
	c.mu.RLock()
	entry, exists := c.items[key]
	c.mu.RUnlock()

	if !exists {
		c.misses.Add(1)
		return nil, false
	}

	// Fully expired (past stale window): evict and report miss.
	if entry.IsExpired() && !entry.IsStale(c.staleWhileRevalidate) {
		c.mu.Lock()
		c.removeLocked(key)
		c.mu.Unlock()
		c.misses.Add(1)
		return nil, false
	}

	// Promote in LRU order.
	c.mu.Lock()
	if node, ok := c.nodes[key]; ok {
		c.order.MoveToFront(node)
	}
	c.mu.Unlock()

	c.hits.Add(1)
	return entry, true
}

// Put inserts or replaces an entry in the cache. If the entry has a zero TTL
// the cache's default TTL is applied. Eviction is performed after insertion if
// capacity limits are exceeded.
func (c *memoryCache) Put(key string, entry *Entry) {
	if entry == nil {
		return
	}

	// Apply default TTL when none is specified.
	if entry.TTL <= 0 {
		entry.TTL = c.defaultTTL
	}

	// Record creation time if not already set.
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = time.Now()
	}

	// Compute size from body length if not explicitly set.
	if entry.Size <= 0 {
		entry.Size = int64(len(entry.Body))
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	// Replace existing entry.
	if old, exists := c.items[key]; exists {
		c.currentSize -= old.Size
		c.items[key] = entry
		c.currentSize += entry.Size
		if node, ok := c.nodes[key]; ok {
			c.order.MoveToFront(node)
		}
		return
	}

	// Insert new entry.
	c.items[key] = entry
	c.currentSize += entry.Size
	node := c.order.PushFront(key)
	c.nodes[key] = node

	// Evict until within limits.
	c.evictLocked()
}

// Invalidate removes a single entry by exact key. Returns true if found.
func (c *memoryCache) Invalidate(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.removeLocked(key)
}

// InvalidatePrefix removes all entries whose keys begin with prefix.
func (c *memoryCache) InvalidatePrefix(prefix string) int {
	c.mu.Lock()
	defer c.mu.Unlock()

	var removed int
	for key := range c.items {
		if strings.HasPrefix(key, prefix) {
			c.removeLocked(key)
			removed++
		}
	}
	return removed
}

// Len returns the number of entries currently in the cache.
func (c *memoryCache) Len() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.items)
}

// Size returns the aggregate body-size of all cached entries in bytes.
func (c *memoryCache) Size() int64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.currentSize
}

// Stats returns a point-in-time snapshot of cache statistics.
func (c *memoryCache) Stats() Stats {
	c.mu.RLock()
	entries := len(c.items)
	size := c.currentSize
	c.mu.RUnlock()

	return Stats{
		Hits:      c.hits.Load(),
		Misses:    c.misses.Load(),
		Entries:   entries,
		SizeBytes: size,
		Evictions: c.evictions.Load(),
	}
}

// removeLocked removes a single entry. Caller must hold c.mu (write lock).
func (c *memoryCache) removeLocked(key string) bool {
	entry, exists := c.items[key]
	if !exists {
		return false
	}

	c.currentSize -= entry.Size
	delete(c.items, key)

	if node, ok := c.nodes[key]; ok {
		c.order.Remove(node)
		delete(c.nodes, key)
	}
	return true
}

// evictLocked removes the least-recently-used entries until both the entry
// count and memory limits are satisfied. Caller must hold c.mu (write lock).
func (c *memoryCache) evictLocked() {
	for c.maxEntries > 0 && len(c.items) > c.maxEntries {
		evictedKey := c.order.RemoveBack()
		if evictedKey == "" {
			break
		}
		if entry, ok := c.items[evictedKey]; ok {
			c.currentSize -= entry.Size
			delete(c.items, evictedKey)
		}
		delete(c.nodes, evictedKey)
		c.evictions.Add(1)

		c.logger.Debug("entry evicted (max entries)",
			slog.String("key", evictedKey),
		)
	}

	for c.maxSizeBytes > 0 && c.currentSize > c.maxSizeBytes {
		evictedKey := c.order.RemoveBack()
		if evictedKey == "" {
			break
		}
		if entry, ok := c.items[evictedKey]; ok {
			c.currentSize -= entry.Size
			delete(c.items, evictedKey)
		}
		delete(c.nodes, evictedKey)
		c.evictions.Add(1)

		c.logger.Debug("entry evicted (memory limit)",
			slog.String("key", evictedKey),
		)
	}
}
