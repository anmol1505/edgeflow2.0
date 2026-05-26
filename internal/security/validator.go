package security

import (
	"log/slog"
	"net/http"
	"strings"

	"github.com/anmolseth/edgeflow/internal/config"
)

// defaultBlockedAgents is the built-in set of User-Agent sub-strings that are
// considered malicious or unwanted. Operators can extend this via configuration
// in the future; for now it provides a reasonable baseline.
var defaultBlockedAgents = []string{
	"sqlmap",
	"nikto",
	"dirbuster",
	"nmap",
	"masscan",
	"zgrab",
	"gobuster",
	"httprobe",
	"nuclei",
	"wpscan",
}

// Validator enforces request-level constraints such as maximum body size and
// User-Agent filtering. Requests that violate these constraints are rejected
// before reaching the upstream proxy.
type Validator struct {
	maxBodySize   int64
	blockedAgents []string
	logger        *slog.Logger
}

// NewValidator creates a Validator from the given configuration.
//
// If [config.SecurityConfig.MaxRequestBodySize] is zero the body size check is
// effectively disabled (all sizes are allowed).
func NewValidator(cfg config.SecurityConfig, logger *slog.Logger) *Validator {
	return &Validator{
		maxBodySize:   cfg.MaxRequestBodySize,
		blockedAgents: defaultBlockedAgents,
		logger:        logger.With("component", "validator"),
	}
}

// Middleware returns an [http.Handler] middleware that validates every incoming
// request against the configured constraints.
//
// Checks performed (in order):
//  1. User-Agent filtering: requests whose User-Agent header contains any of
//     the blocked sub-strings (case-insensitive) receive 403 Forbidden.
//  2. Body size limiting: if a max body size is configured and the request
//     includes a Content-Length that exceeds the limit, the middleware responds
//     with 413 Payload Too Large. For requests without Content-Length the body
//     is wrapped with [http.MaxBytesReader] so the limit is still enforced when
//     the handler reads the body.
func (v *Validator) Middleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// --- User-Agent filtering ---
			ua := strings.ToLower(r.Header.Get("User-Agent"))
			if ua != "" {
				for _, blocked := range v.blockedAgents {
					if strings.Contains(ua, strings.ToLower(blocked)) {
						v.logger.Warn("blocked request from bad bot",
							"user_agent", r.Header.Get("User-Agent"),
							"ip", extractClientIP(r),
							"path", r.URL.Path,
						)
						writeJSONError(w, "forbidden: blocked user agent", http.StatusForbidden)
						return
					}
				}
			}

			// --- Body size enforcement ---
			if v.maxBodySize > 0 {
				if r.ContentLength > v.maxBodySize {
					v.logger.Warn("request body too large",
						"content_length", r.ContentLength,
						"max_body_size", v.maxBodySize,
						"ip", extractClientIP(r),
						"path", r.URL.Path,
					)
					writeJSONError(w, "payload too large", http.StatusRequestEntityTooLarge)
					return
				}

				// Wrap the body so that even chunked requests without a
				// Content-Length are capped.
				r.Body = http.MaxBytesReader(w, r.Body, v.maxBodySize)
			}

			next.ServeHTTP(w, r)
		})
	}
}
