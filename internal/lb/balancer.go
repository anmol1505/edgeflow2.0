// Package lb provides load-balancing strategies and health management for
// EdgeFlow's origin pool. It supports round-robin, weighted round-robin,
// and least-connections algorithms, along with active/passive health checking
// and per-origin circuit breakers.
package lb

import (
	"errors"
	"fmt"
	"net/url"
	"sync/atomic"

	"github.com/anmolseth/edgeflow/internal/config"
)

// ErrNoHealthyOrigins is returned when every origin in the pool has been
// marked unhealthy and no request can be routed.
var ErrNoHealthyOrigins = errors.New("lb: no healthy origins available")

// ErrUnknownStrategy is returned when NewBalancer receives a strategy name
// that is not recognised.
var ErrUnknownStrategy = errors.New("lb: unknown balancing strategy")

// Origin represents a backend origin server. It tracks health state and active
// connection counts using atomic operations so that concurrent readers and
// writers never need to hold a mutex.
type Origin struct {
	// Name is a human-readable label used in logs and metrics.
	Name string

	// URL is the parsed base URL of the upstream server.
	URL *url.URL

	// Weight influences traffic share when using weighted strategies.
	// Higher values receive proportionally more requests.
	Weight int

	// MaxConnections is the maximum number of concurrent connections allowed
	// to this origin. Zero means unlimited.
	MaxConnections int

	// healthy tracks whether the origin is considered available for traffic.
	healthy atomic.Bool

	// activeConns tracks the number of in-flight requests to this origin.
	activeConns atomic.Int64
}

// IsHealthy reports whether the origin is currently considered healthy.
func (o *Origin) IsHealthy() bool {
	return o.healthy.Load()
}

// SetHealthy updates the origin's health state.
func (o *Origin) SetHealthy(healthy bool) {
	o.healthy.Store(healthy)
}

// IncrConns atomically increments the active connection count and returns
// the new value.
func (o *Origin) IncrConns() int64 {
	return o.activeConns.Add(1)
}

// DecrConns atomically decrements the active connection count and returns
// the new value. It floors at zero to guard against mismatched calls.
func (o *Origin) DecrConns() int64 {
	for {
		cur := o.activeConns.Load()
		if cur <= 0 {
			return 0
		}
		if o.activeConns.CompareAndSwap(cur, cur-1) {
			return cur - 1
		}
	}
}

// ActiveConns returns the current number of in-flight connections.
func (o *Origin) ActiveConns() int64 {
	return o.activeConns.Load()
}

// HasCapacity reports whether the origin can accept another connection.
// If MaxConnections is zero the origin has unlimited capacity.
func (o *Origin) HasCapacity() bool {
	if o.MaxConnections <= 0 {
		return true
	}
	return o.activeConns.Load() < int64(o.MaxConnections)
}

// Balancer selects an origin from the pool for each incoming request.
// Implementations must be safe for concurrent use by multiple goroutines.
type Balancer interface {
	// Next returns the next healthy origin to route a request to.
	// It returns ErrNoHealthyOrigins if no suitable origin is available.
	Next() (*Origin, error)

	// Report informs the balancer about the outcome of a request so it can
	// adjust internal state (e.g. connection counts, failure tracking).
	Report(origin *Origin, success bool)

	// Origins returns all configured origins regardless of health state.
	Origins() []*Origin

	// HealthyOrigins returns only origins that are currently healthy.
	HealthyOrigins() []*Origin
}

// NewOriginFromConfig constructs an Origin from the declarative OriginConfig.
// It parses the URL and sets the initial health state to healthy.
func NewOriginFromConfig(cfg config.OriginConfig) (*Origin, error) {
	parsed, err := url.Parse(cfg.URL)
	if err != nil {
		return nil, fmt.Errorf("lb: parsing origin URL %q: %w", cfg.URL, err)
	}

	if parsed.Scheme == "" || parsed.Host == "" {
		return nil, fmt.Errorf("lb: origin URL %q must have a scheme and host", cfg.URL)
	}

	weight := cfg.Weight
	if weight <= 0 {
		weight = 1
	}

	o := &Origin{
		Name:           cfg.Name,
		URL:            parsed,
		Weight:         weight,
		MaxConnections: cfg.MaxConnections,
	}
	o.healthy.Store(true)
	return o, nil
}

// NewBalancer creates a Balancer that uses the named strategy.
// Recognised strategies: "round_robin", "least_connections", "weighted".
func NewBalancer(strategy string, origins []*Origin) (Balancer, error) {
	if len(origins) == 0 {
		return nil, errors.New("lb: at least one origin is required")
	}

	switch strategy {
	case "round_robin":
		return newRoundRobin(origins), nil
	case "least_connections":
		return newLeastConn(origins), nil
	case "weighted":
		return newWeightedRoundRobin(origins), nil
	default:
		return nil, fmt.Errorf("%w: %q", ErrUnknownStrategy, strategy)
	}
}

// healthyOrigins is a shared helper that filters a slice down to healthy entries.
func healthyOrigins(origins []*Origin) []*Origin {
	healthy := make([]*Origin, 0, len(origins))
	for _, o := range origins {
		if o.IsHealthy() {
			healthy = append(healthy, o)
		}
	}
	return healthy
}
