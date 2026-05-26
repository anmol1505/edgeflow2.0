package lb

import (
	"sync/atomic"
	"time"
)

// State represents the current state of a circuit breaker.
type State int32

const (
	// StateClosed is the normal operating state. Requests are allowed through
	// and failures are counted.
	StateClosed State = iota

	// StateOpen indicates the failure threshold has been exceeded. All
	// requests are rejected until the recovery timeout elapses.
	StateOpen

	// StateHalfOpen allows a limited number of probe requests through to
	// test whether the origin has recovered.
	StateHalfOpen
)

// String returns a human-readable name for the circuit breaker state.
func (s State) String() string {
	switch s {
	case StateClosed:
		return "closed"
	case StateOpen:
		return "open"
	case StateHalfOpen:
		return "half-open"
	default:
		return "unknown"
	}
}

// CircuitBreaker protects an individual origin from cascading failures.
//
// While in StateClosed the breaker counts consecutive failures. Once the
// threshold is reached it transitions to StateOpen, rejecting all requests
// until recoveryTimeout has elapsed. After the timeout the breaker moves
// to StateHalfOpen, allowing up to halfOpenMax probe requests. If a probe
// succeeds the breaker resets to StateClosed; if it fails the breaker returns
// to StateOpen.
//
// All public methods are safe for concurrent use.
type CircuitBreaker struct {
	state           atomic.Int32
	failures        atomic.Int64
	threshold       int64
	recoveryTimeout time.Duration
	lastFailure     atomic.Int64 // unix nanosecond timestamp
	halfOpenMax     int64
	halfOpenCount   atomic.Int64
}

// NewCircuitBreaker creates a CircuitBreaker with the given failure threshold
// and recovery timeout. halfOpenMax defaults to 1 if not configured externally;
// callers can set it after construction.
func NewCircuitBreaker(threshold int64, recoveryTimeout time.Duration) *CircuitBreaker {
	cb := &CircuitBreaker{
		threshold:       threshold,
		recoveryTimeout: recoveryTimeout,
		halfOpenMax:     1,
	}
	cb.state.Store(int32(StateClosed))
	return cb
}

// Allow reports whether a request should be allowed through the breaker.
//
// In StateClosed it always returns true. In StateOpen it checks whether the
// recovery timeout has elapsed; if so, it transitions to StateHalfOpen. In
// StateHalfOpen it allows up to halfOpenMax concurrent probe requests.
func (cb *CircuitBreaker) Allow() bool {
	switch State(cb.state.Load()) {
	case StateClosed:
		return true

	case StateOpen:
		lastFail := cb.lastFailure.Load()
		elapsed := time.Since(time.Unix(0, lastFail))
		if elapsed >= cb.recoveryTimeout {
			// Attempt transition to half-open. Only one goroutine wins.
			if cb.state.CompareAndSwap(int32(StateOpen), int32(StateHalfOpen)) {
				cb.halfOpenCount.Store(0)
			}
			return cb.allowHalfOpen()
		}
		return false

	case StateHalfOpen:
		return cb.allowHalfOpen()

	default:
		return false
	}
}

// allowHalfOpen permits requests up to the halfOpenMax limit.
func (cb *CircuitBreaker) allowHalfOpen() bool {
	count := cb.halfOpenCount.Add(1)
	return count <= cb.halfOpenMax
}

// RecordSuccess records a successful request outcome. In StateHalfOpen this
// resets the breaker to StateClosed. In StateClosed it resets the failure
// counter.
func (cb *CircuitBreaker) RecordSuccess() {
	state := State(cb.state.Load())
	switch state {
	case StateHalfOpen:
		// Recovery confirmed — close the breaker.
		cb.state.Store(int32(StateClosed))
		cb.failures.Store(0)
		cb.halfOpenCount.Store(0)
	case StateClosed:
		cb.failures.Store(0)
	}
}

// RecordFailure records a failed request outcome. In StateClosed it increments
// the failure counter and transitions to StateOpen if the threshold is reached.
// In StateHalfOpen it immediately transitions back to StateOpen.
func (cb *CircuitBreaker) RecordFailure() {
	cb.lastFailure.Store(time.Now().UnixNano())

	state := State(cb.state.Load())
	switch state {
	case StateClosed:
		n := cb.failures.Add(1)
		if n >= cb.threshold {
			cb.state.Store(int32(StateOpen))
		}
	case StateHalfOpen:
		// Probe failed — reopen.
		cb.state.Store(int32(StateOpen))
		cb.halfOpenCount.Store(0)
	}
}

// State returns the current circuit breaker state.
func (cb *CircuitBreaker) State() State {
	return State(cb.state.Load())
}

// Reset forces the circuit breaker back to StateClosed with zeroed counters.
// This is primarily useful for testing and administrative overrides.
func (cb *CircuitBreaker) Reset() {
	cb.state.Store(int32(StateClosed))
	cb.failures.Store(0)
	cb.halfOpenCount.Store(0)
}
