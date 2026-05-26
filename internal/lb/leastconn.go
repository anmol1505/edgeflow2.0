package lb

import (
	"sync/atomic"
)

// leastConn selects the healthy origin with the fewest active connections.
// When two origins have equal connection counts, tie-breaking follows
// round-robin order to ensure even spread under uniform load.
type leastConn struct {
	origins []*Origin
	counter atomic.Uint64
}

// newLeastConn creates a least-connections balancer over the given origin pool.
func newLeastConn(origins []*Origin) *leastConn {
	return &leastConn{
		origins: origins,
	}
}

// Next returns the healthy origin with the lowest active connection count.
// If multiple origins share the minimum, the first one encountered in
// round-robin scan order is selected so that ties rotate fairly.
func (lc *leastConn) Next() (*Origin, error) {
	n := uint64(len(lc.origins))
	if n == 0 {
		return nil, ErrNoHealthyOrigins
	}

	// Use the counter as a starting offset so that tie-breaking rotates
	// across calls rather than always favouring the first origin.
	start := lc.counter.Add(1) - 1

	var best *Origin
	var bestConns int64

	for i := uint64(0); i < n; i++ {
		o := lc.origins[(start+i)%n]
		if !o.IsHealthy() {
			continue
		}

		conns := o.ActiveConns()
		if best == nil || conns < bestConns {
			best = o
			bestConns = conns
		}
	}

	if best == nil {
		return nil, ErrNoHealthyOrigins
	}
	return best, nil
}

// Report is a no-op — the balancer reads ActiveConns() on each call to Next
// so no extra bookkeeping is needed.
func (lc *leastConn) Report(_ *Origin, _ bool) {}

// Origins returns all configured origins.
func (lc *leastConn) Origins() []*Origin {
	return lc.origins
}

// HealthyOrigins returns only origins currently marked healthy.
func (lc *leastConn) HealthyOrigins() []*Origin {
	return healthyOrigins(lc.origins)
}
