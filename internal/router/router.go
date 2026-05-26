// Package router provides request routing for EdgeFlow's multi-node topology.
//
// The router matches incoming HTTP requests against an ordered set of rules
// based on host, path prefix, and HTTP method. Matched rules are stored in
// the request context so downstream handlers can inspect which backend was
// selected.
package router

import (
	"context"
	"log/slog"
	"net/http"
	"sort"
	"strings"
)

// ctxKey is an unexported type used for context keys to prevent collisions.
type ctxKey string

// matchedRuleKey is the context key under which the matched [Rule] is stored.
const matchedRuleKey ctxKey = "router_matched_rule"

// Rule defines a routing rule for matching incoming HTTP requests to a
// backend. Rules are evaluated in priority order (highest first); the first
// match wins.
type Rule struct {
	// Host is an exact hostname or wildcard pattern (e.g. "*.example.com").
	// An empty Host matches all hosts.
	Host string

	// PathPrefix restricts the rule to requests whose URL path starts with
	// this prefix. An empty PathPrefix matches all paths.
	PathPrefix string

	// Methods lists the HTTP methods this rule applies to (e.g. ["GET","POST"]).
	// An empty slice matches all methods.
	Methods []string

	// Backend is the target backend name or URL that matched requests should
	// be routed to.
	Backend string

	// Priority controls evaluation order. Higher values are checked first.
	// Rules with equal priority are evaluated in their original order.
	Priority int
}

// Router distributes incoming requests to edge nodes based on an ordered set
// of routing rules. It is safe for concurrent use; rules are immutable after
// construction.
type Router struct {
	rules  []Rule
	logger *slog.Logger
}

// New creates a Router from the supplied rules. Rules are sorted by priority
// (descending) so that higher-priority rules are evaluated first during
// matching. The original slice is not modified.
func New(rules []Rule, logger *slog.Logger) *Router {
	// Copy to avoid mutating the caller's slice.
	sorted := make([]Rule, len(rules))
	copy(sorted, rules)

	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].Priority > sorted[j].Priority
	})

	if logger == nil {
		logger = slog.Default()
	}

	return &Router{
		rules:  sorted,
		logger: logger.With(slog.String("component", "router")),
	}
}

// Match finds the first rule that matches r. It returns the matching rule and
// true, or a zero-value Rule and false if no rule matches.
func (rt *Router) Match(r *http.Request) (*Rule, bool) {
	host := requestHost(r)

	for i := range rt.rules {
		rule := &rt.rules[i]

		if !matchHost(rule.Host, host) {
			continue
		}
		if !matchPath(rule.PathPrefix, r.URL.Path) {
			continue
		}
		if !matchMethod(rule.Methods, r.Method) {
			continue
		}

		rt.logger.Debug("rule matched",
			slog.String("host", host),
			slog.String("path", r.URL.Path),
			slog.String("method", r.Method),
			slog.String("backend", rule.Backend),
			slog.Int("priority", rule.Priority),
		)

		return rule, true
	}

	return nil, false
}

// Middleware returns HTTP middleware that matches each request against the
// router's rules. When a match is found the matched [Rule] is stored in the
// request context (accessible via [MatchedRule]). Unmatched requests are
// passed through unchanged.
func (rt *Router) Middleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if rule, ok := rt.Match(r); ok {
				ctx := context.WithValue(r.Context(), matchedRuleKey, rule)
				r = r.WithContext(ctx)
			}
			next.ServeHTTP(w, r)
		})
	}
}

// MatchedRule retrieves the routing rule stored in ctx by [Router.Middleware].
// If no rule matched, it returns nil.
func MatchedRule(ctx context.Context) *Rule {
	rule, _ := ctx.Value(matchedRuleKey).(*Rule)
	return rule
}

// Rules returns a copy of the router's sorted rule set.
func (rt *Router) Rules() []Rule {
	dst := make([]Rule, len(rt.rules))
	copy(dst, rt.rules)
	return dst
}

// ---------- matching helpers ----------

// requestHost extracts the hostname from the request, stripping any port
// suffix.
func requestHost(r *http.Request) string {
	host := r.Host
	if host == "" {
		host = r.URL.Host
	}
	// Strip port if present.
	if idx := strings.LastIndexByte(host, ':'); idx != -1 {
		// Avoid trimming IPv6 addresses (contain multiple colons).
		if strings.Count(host, ":") == 1 {
			host = host[:idx]
		}
	}
	return strings.ToLower(host)
}

// matchHost checks whether the request host matches the rule's host pattern.
// An empty pattern matches everything. A pattern starting with "*." matches
// any subdomain (e.g. "*.example.com" matches "foo.example.com" and
// "bar.baz.example.com").
func matchHost(pattern, host string) bool {
	if pattern == "" {
		return true
	}
	pattern = strings.ToLower(pattern)

	if pattern == host {
		return true
	}

	// Wildcard: *.example.com
	if strings.HasPrefix(pattern, "*.") {
		suffix := pattern[1:] // ".example.com"
		return strings.HasSuffix(host, suffix) && host != suffix[1:]
	}

	return false
}

// matchPath reports whether the request path starts with the rule's prefix.
// An empty prefix matches everything.
func matchPath(prefix, path string) bool {
	if prefix == "" {
		return true
	}
	return strings.HasPrefix(path, prefix)
}

// matchMethod checks whether the request method is in the allowed list.
// An empty list matches all methods.
func matchMethod(methods []string, method string) bool {
	if len(methods) == 0 {
		return true
	}
	for _, m := range methods {
		if strings.EqualFold(m, method) {
			return true
		}
	}
	return false
}
