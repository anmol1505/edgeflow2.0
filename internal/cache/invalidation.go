package cache

import (
	"context"
	"log/slog"
)

// InvalidationType classifies the scope of a cache invalidation request.
type InvalidationType int

const (
	// InvalidateExact removes a single entry by its exact cache key.
	InvalidateExact InvalidationType = iota

	// InvalidatePrefix removes all entries whose keys share a common prefix.
	InvalidatePrefix

	// InvalidateBatch removes a specific set of cache keys.
	InvalidateBatch

	// InvalidateAll purges the entire cache.
	InvalidateAll
)

// String returns a human-readable label for the invalidation type.
func (t InvalidationType) String() string {
	switch t {
	case InvalidateExact:
		return "exact"
	case InvalidatePrefix:
		return "prefix"
	case InvalidateBatch:
		return "batch"
	case InvalidateAll:
		return "all"
	default:
		return "unknown"
	}
}

// InvalidationRequest describes a cache invalidation operation.
type InvalidationRequest struct {
	// Type selects the invalidation strategy.
	Type InvalidationType

	// Key is the exact cache key to invalidate (used with InvalidateExact).
	Key string

	// Prefix is the key prefix to match (used with InvalidatePrefix).
	Prefix string

	// Keys is a list of cache keys to invalidate (used with InvalidateBatch).
	Keys []string
}

// Invalidator processes [InvalidationRequest] values against a [Cache].
type Invalidator struct {
	cache  Cache
	logger *slog.Logger
}

// NewInvalidator creates an Invalidator bound to the given cache.
func NewInvalidator(c Cache, logger *slog.Logger) *Invalidator {
	return &Invalidator{cache: c, logger: logger}
}

// Process executes a single invalidation request and returns the number of
// entries that were removed.
func (inv *Invalidator) Process(req InvalidationRequest) int {
	var removed int

	switch req.Type {
	case InvalidateExact:
		if inv.cache.Invalidate(req.Key) {
			removed = 1
		}
		inv.logger.Debug("invalidation processed",
			slog.String("type", req.Type.String()),
			slog.String("key", req.Key),
			slog.Int("removed", removed),
		)

	case InvalidatePrefix:
		removed = inv.cache.InvalidatePrefix(req.Prefix)
		inv.logger.Debug("invalidation processed",
			slog.String("type", req.Type.String()),
			slog.String("prefix", req.Prefix),
			slog.Int("removed", removed),
		)

	case InvalidateBatch:
		for _, key := range req.Keys {
			if inv.cache.Invalidate(key) {
				removed++
			}
		}
		inv.logger.Debug("invalidation processed",
			slog.String("type", req.Type.String()),
			slog.Int("keys_requested", len(req.Keys)),
			slog.Int("removed", removed),
		)

	case InvalidateAll:
		removed = inv.cache.InvalidatePrefix("") // empty prefix matches everything
		inv.logger.Info("full cache invalidation",
			slog.Int("removed", removed),
		)
	}

	return removed
}

// StaleEntry is sent through the revalidation channel so the background
// revalidator knows which cache key needs refreshing.
type StaleEntry struct {
	// Key is the cache key that should be revalidated.
	Key string

	// Entry is the stale cached response. It is provided for informational
	// purposes (e.g. conditional request headers).
	Entry *Entry
}

// Revalidator runs a background goroutine that processes stale cache entries.
//
// Callers push [StaleEntry] values into the channel returned by [Queue]. The
// revalidator consumes them and, for now, simply removes the stale entry so
// the next request triggers a fresh upstream fetch. A production extension
// would issue a conditional GET to the origin here.
type Revalidator struct {
	cache  Cache
	queue  chan StaleEntry
	logger *slog.Logger
}

// NewRevalidator creates a Revalidator with an internal buffered channel of
// the given size.
func NewRevalidator(c Cache, bufferSize int, logger *slog.Logger) *Revalidator {
	if bufferSize <= 0 {
		bufferSize = 256
	}
	return &Revalidator{
		cache:  c,
		queue:  make(chan StaleEntry, bufferSize),
		logger: logger,
	}
}

// Queue returns the channel that callers should send stale entries to.
func (rv *Revalidator) Queue() chan<- StaleEntry {
	return rv.queue
}

// Start launches the background revalidation loop. It blocks until ctx is
// cancelled; callers should run it in a separate goroutine.
//
//	go revalidator.Start(ctx)
func (rv *Revalidator) Start(ctx context.Context) {
	rv.logger.Info("stale-while-revalidate background worker started")

	for {
		select {
		case <-ctx.Done():
			rv.logger.Info("revalidator shutting down", slog.String("reason", ctx.Err().Error()))
			return

		case stale, ok := <-rv.queue:
			if !ok {
				rv.logger.Info("revalidator channel closed, shutting down")
				return
			}

			// In a full implementation this would issue a conditional GET to
			// the origin using the stale entry's ETag / Last-Modified headers
			// and update the cache with the fresh response. For now we simply
			// invalidate the stale entry so the next request fetches fresh
			// data from upstream.
			rv.cache.Invalidate(stale.Key)

			rv.logger.Debug("stale entry revalidated (invalidated)",
				slog.String("key", stale.Key),
				slog.String("etag", stale.Entry.ETag),
			)
		}
	}
}
