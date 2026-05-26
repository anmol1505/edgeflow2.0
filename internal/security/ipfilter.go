package security

import (
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"

	"github.com/anmolseth/edgeflow/internal/config"
)

// IPFilter checks incoming requests against allowlist and blocklist rules.
//
// Filtering logic:
//   - If the allowlist is non-empty, only IPs matching an allowlist entry are
//     permitted; all others are blocked.
//   - If only a blocklist is configured, any IP matching a blocklist entry is
//     blocked; all others are permitted.
//   - Both lists may be active simultaneously. In that case the allowlist is
//     checked first: if the IP is not in the allowlist, it is rejected. If it
//     is in the allowlist but also matches the blocklist, it is still rejected
//     (blocklist takes precedence for overlapping entries).
//
// All entries are stored as [*net.IPNet] so both individual addresses
// (e.g. "10.0.0.1/32") and CIDR ranges (e.g. "192.168.1.0/24") are
// supported.
type IPFilter struct {
	allowlist []*net.IPNet
	blocklist []*net.IPNet
	mu        sync.RWMutex
	logger    *slog.Logger
}

// NewIPFilter creates an IPFilter from the supplied configuration. Each entry
// in [config.IPFilterConfig.Allowlist] and [config.IPFilterConfig.Blocklist] is
// parsed as a CIDR. Bare IP addresses (without a prefix length) are treated as
// /32 (IPv4) or /128 (IPv6).
//
// An error is returned if any entry cannot be parsed.
func NewIPFilter(cfg config.IPFilterConfig, logger *slog.Logger) (*IPFilter, error) {
	f := &IPFilter{
		logger: logger.With("component", "ipfilter"),
	}

	for _, cidr := range cfg.Allowlist {
		network, err := parseCIDR(cidr)
		if err != nil {
			return nil, fmt.Errorf("ipfilter: invalid allowlist entry %q: %w", cidr, err)
		}
		f.allowlist = append(f.allowlist, network)
	}

	for _, cidr := range cfg.Blocklist {
		network, err := parseCIDR(cidr)
		if err != nil {
			return nil, fmt.Errorf("ipfilter: invalid blocklist entry %q: %w", cidr, err)
		}
		f.blocklist = append(f.blocklist, network)
	}

	f.logger.Info("IP filter initialised",
		"allowlist_entries", len(f.allowlist),
		"blocklist_entries", len(f.blocklist),
	)

	return f, nil
}

// parseCIDR parses a CIDR string. If the input is a plain IP address (no slash)
// it is normalised to a host-only CIDR (/32 for IPv4, /128 for IPv6).
func parseCIDR(cidr string) (*net.IPNet, error) {
	if !strings.Contains(cidr, "/") {
		ip := net.ParseIP(cidr)
		if ip == nil {
			return nil, fmt.Errorf("invalid IP address: %s", cidr)
		}
		bits := 32
		if ip.To4() == nil {
			bits = 128
		}
		return &net.IPNet{
			IP:   ip,
			Mask: net.CIDRMask(bits, bits),
		}, nil
	}

	_, network, err := net.ParseCIDR(cidr)
	if err != nil {
		return nil, err
	}
	return network, nil
}

// IsAllowed reports whether the given IP string is permitted through the
// filter. It is safe for concurrent use.
func (f *IPFilter) IsAllowed(ip string) bool {
	parsed := net.ParseIP(ip)
	if parsed == nil {
		// Unparseable IPs are always blocked.
		f.logger.Warn("could not parse IP address", "ip", ip)
		return false
	}

	f.mu.RLock()
	defer f.mu.RUnlock()

	// When an allowlist is configured, the IP must appear in it.
	if len(f.allowlist) > 0 {
		if !f.matchesAny(parsed, f.allowlist) {
			return false
		}
	}

	// If the IP appears in the blocklist it is rejected regardless.
	if len(f.blocklist) > 0 {
		if f.matchesAny(parsed, f.blocklist) {
			return false
		}
	}

	return true
}

// matchesAny reports whether ip is contained in any of the given networks.
// The caller must hold at least a read lock on f.mu.
func (f *IPFilter) matchesAny(ip net.IP, networks []*net.IPNet) bool {
	for _, n := range networks {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// AddToAllowlist parses cidr and appends it to the allowlist. It is safe for
// concurrent use.
func (f *IPFilter) AddToAllowlist(cidr string) error {
	network, err := parseCIDR(cidr)
	if err != nil {
		return fmt.Errorf("ipfilter: invalid CIDR %q: %w", cidr, err)
	}

	f.mu.Lock()
	f.allowlist = append(f.allowlist, network)
	f.mu.Unlock()

	f.logger.Info("added entry to allowlist", "cidr", cidr)
	return nil
}

// AddToBlocklist parses cidr and appends it to the blocklist. It is safe for
// concurrent use.
func (f *IPFilter) AddToBlocklist(cidr string) error {
	network, err := parseCIDR(cidr)
	if err != nil {
		return fmt.Errorf("ipfilter: invalid CIDR %q: %w", cidr, err)
	}

	f.mu.Lock()
	f.blocklist = append(f.blocklist, network)
	f.mu.Unlock()

	f.logger.Info("added entry to blocklist", "cidr", cidr)
	return nil
}

// RemoveFromBlocklist removes the first blocklist entry whose string
// representation matches cidr. If no match is found the call is a no-op. It is
// safe for concurrent use.
func (f *IPFilter) RemoveFromBlocklist(cidr string) {
	target, err := parseCIDR(cidr)
	if err != nil {
		return
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	for i, n := range f.blocklist {
		if n.String() == target.String() {
			f.blocklist = append(f.blocklist[:i], f.blocklist[i+1:]...)
			f.logger.Info("removed entry from blocklist", "cidr", cidr)
			return
		}
	}
}

// Middleware returns an [http.Handler] middleware that rejects requests from
// disallowed IPs with 403 Forbidden and a JSON error body.
func (f *IPFilter) Middleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ip := extractClientIP(r)

			if !f.IsAllowed(ip) {
				f.logger.Warn("request blocked by IP filter",
					"ip", ip,
					"path", r.URL.Path,
				)
				writeJSONError(w, "forbidden", http.StatusForbidden)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

// extractClientIP determines the real client IP from the request.
//
// It checks, in order:
//  1. X-Real-IP header
//  2. The first entry in X-Forwarded-For
//  3. [http.Request.RemoteAddr] (stripping the port)
//
// This is intentionally a package-level helper so all security components share
// the same extraction logic.
func extractClientIP(r *http.Request) string {
	// Prefer X-Real-IP when available.
	if ip := strings.TrimSpace(r.Header.Get("X-Real-IP")); ip != "" {
		return ip
	}

	// Fall back to the first X-Forwarded-For entry.
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		parts := strings.SplitN(xff, ",", 2)
		if ip := strings.TrimSpace(parts[0]); ip != "" {
			return ip
		}
	}

	// Last resort: RemoteAddr.
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		// RemoteAddr might not have a port (unlikely but handle it).
		return r.RemoteAddr
	}
	return host
}
