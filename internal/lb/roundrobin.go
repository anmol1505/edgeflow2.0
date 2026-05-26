package lb

import (
	"sync/atomic"
)

// roundRobin distributes requests evenly across healthy origins using an
// atomically-incremented counter. Unhealthy origins are skipped transparently.
type roundRobin struct {
	origins []*Origin
	counter atomic.Uint64
}

// newRoundRobin creates a round-robin balancer over the given origin pool.
func newRoundRobin(origins []*Origin) *roundRobin {
	return &roundRobin{
		origins: origins,
	}
}

// Next returns the next healthy origin in round-robin order.
// It makes at most len(origins) attempts before giving up with
// ErrNoHealthyOrigins.
func (rr *roundRobin) Next() (*Origin, error) {
	n := uint64(len(rr.origins))
	if n == 0 {
		return nil, ErrNoHealthyOrigins
	}

	// Atomically obtain a unique index and scan forward for a healthy origin.
	idx := rr.counter.Add(1) - 1
	for i := uint64(0); i < n; i++ {
		o := rr.origins[(idx+i)%n]
		if o.IsHealthy() {
			return o, nil
		}
	}
	return nil, ErrNoHealthyOrigins
}

// Report is a no-op for basic round-robin — it does not adapt to outcomes.
func (rr *roundRobin) Report(_ *Origin, _ bool) {}

// Origins returns all configured origins.
func (rr *roundRobin) Origins() []*Origin {
	return rr.origins
}

// HealthyOrigins returns only origins currently marked healthy.
func (rr *roundRobin) HealthyOrigins() []*Origin {
	return healthyOrigins(rr.origins)
}
