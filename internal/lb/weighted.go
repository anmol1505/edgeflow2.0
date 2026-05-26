package lb

import (
	"sync"
)

// weightedRoundRobin implements a GCD-based weighted round-robin algorithm.
//
// The classic algorithm works as follows:
//   - Maintain a current index and a current weight counter.
//   - On each call to Next, advance the index. When wrapping back to zero,
//     decrease the current weight by the GCD of all weights.
//   - If the current weight reaches zero, reset it to the max weight.
//   - Return the first origin whose weight is >= the current weight.
//
// Unhealthy origins are skipped dynamically; the effective weight set is
// recomputed whenever the healthy population changes.
type weightedRoundRobin struct {
	origins []*Origin

	mu            sync.Mutex
	currentIdx    int
	currentWeight int
	maxWeight     int
	gcdWeight     int
}

// newWeightedRoundRobin creates a weighted round-robin balancer.
func newWeightedRoundRobin(origins []*Origin) *weightedRoundRobin {
	wrr := &weightedRoundRobin{
		origins: origins,
	}
	wrr.recompute()
	return wrr
}

// recompute recalculates maxWeight and gcdWeight from the current healthy
// origins. Must be called with wrr.mu held.
func (wrr *weightedRoundRobin) recompute() {
	wrr.maxWeight = 0
	wrr.gcdWeight = 0
	for _, o := range wrr.origins {
		if !o.IsHealthy() {
			continue
		}
		w := o.Weight
		if w <= 0 {
			w = 1
		}
		if w > wrr.maxWeight {
			wrr.maxWeight = w
		}
		if wrr.gcdWeight == 0 {
			wrr.gcdWeight = w
		} else {
			wrr.gcdWeight = gcd(wrr.gcdWeight, w)
		}
	}
	if wrr.gcdWeight == 0 {
		wrr.gcdWeight = 1
	}
}

// Next returns the next origin according to the weighted round-robin schedule.
func (wrr *weightedRoundRobin) Next() (*Origin, error) {
	wrr.mu.Lock()
	defer wrr.mu.Unlock()

	// Recompute weights each time to account for health changes.
	wrr.recompute()

	if wrr.maxWeight == 0 {
		return nil, ErrNoHealthyOrigins
	}

	n := len(wrr.origins)

	// We attempt at most n * maxWeight iterations (full cycle) before
	// concluding that no healthy origin matches.
	limit := n * wrr.maxWeight
	for attempt := 0; attempt < limit; attempt++ {
		wrr.currentIdx = (wrr.currentIdx + 1) % n
		if wrr.currentIdx == 0 {
			wrr.currentWeight -= wrr.gcdWeight
			if wrr.currentWeight <= 0 {
				wrr.currentWeight = wrr.maxWeight
			}
		}

		o := wrr.origins[wrr.currentIdx]
		if !o.IsHealthy() {
			continue
		}

		w := o.Weight
		if w <= 0 {
			w = 1
		}
		if w >= wrr.currentWeight {
			return o, nil
		}
	}

	return nil, ErrNoHealthyOrigins
}

// Report is a no-op for weighted round-robin.
func (wrr *weightedRoundRobin) Report(_ *Origin, _ bool) {}

// Origins returns all configured origins.
func (wrr *weightedRoundRobin) Origins() []*Origin {
	return wrr.origins
}

// HealthyOrigins returns only origins currently marked healthy.
func (wrr *weightedRoundRobin) HealthyOrigins() []*Origin {
	return healthyOrigins(wrr.origins)
}

// gcd computes the greatest common divisor of two positive integers using
// the Euclidean algorithm.
func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}
