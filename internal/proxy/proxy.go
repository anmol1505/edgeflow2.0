package proxy

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"github.com/anmolseth/edgeflow/internal/config"
	"github.com/anmolseth/edgeflow/internal/observability"
)

// Version is the EdgeFlow build version, set at compile time via ldflags.
// It is injected into response headers for diagnostics.
var Version = "dev"

// Proxy is the core reverse-proxy engine. It wraps [httputil.ReverseProxy]
// with EdgeFlow-specific behaviour: header injection, error handling,
// response annotation, and structured logging.
//
// Proxy implements [http.Handler] and is safe for concurrent use.
type Proxy struct {
	// cfg holds the full EdgeFlow configuration.
	cfg *config.Config

	// origins is the parsed list of upstream origin URLs.
	origins []*url.URL

	// reverseProxy is the underlying stdlib reverse proxy.
	reverseProxy *httputil.ReverseProxy

	// transport is the configured HTTP transport used for upstream requests.
	transport *http.Transport

	// logger is the structured logger used for proxy-level events.
	logger *slog.Logger
}

// New constructs a Proxy from the given configuration. It parses all origin
// URLs, creates a custom transport, and configures the underlying
// [httputil.ReverseProxy] with a custom director, error handler, and response
// modifier.
//
// An error is returned if any origin URL is malformed.
func New(cfg *config.Config, logger *slog.Logger) (*Proxy, error) {
	if len(cfg.Origins) == 0 {
		return nil, fmt.Errorf("proxy: at least one origin is required")
	}

	origins := make([]*url.URL, 0, len(cfg.Origins))
	for _, o := range cfg.Origins {
		u, err := url.Parse(o.URL)
		if err != nil {
			return nil, fmt.Errorf("proxy: parsing origin %q URL %q: %w", o.Name, o.URL, err)
		}
		if u.Scheme == "" || u.Host == "" {
			return nil, fmt.Errorf("proxy: origin %q URL %q must have scheme and host", o.Name, o.URL)
		}
		origins = append(origins, u)
	}

	transport := NewTransport(cfg.Proxy.Transport)

	p := &Proxy{
		cfg:       cfg,
		origins:   origins,
		transport: transport,
		logger:    logger.With(slog.String("component", "proxy")),
	}

	rp := &httputil.ReverseProxy{
		Director:       p.director,
		Transport:      transport,
		ErrorHandler:   p.errorHandler,
		ModifyResponse: p.modifyResponse,
		FlushInterval:  DefaultFlushInterval,
	}

	p.reverseProxy = rp
	return p, nil
}

// ServeHTTP forwards the incoming request to the configured origin server.
// It implements [http.Handler].
func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.reverseProxy.ServeHTTP(w, r)
}

// selectOrigin returns the origin URL to use for the current request.
// In Milestone 1 this always returns the first origin; load-balancing
// strategies will be added in a future milestone.
func (p *Proxy) selectOrigin() *url.URL {
	// TODO(milestone-2): implement round-robin / weighted / random selection.
	return p.origins[0]
}

// director is the [httputil.ReverseProxy] Director function. It rewrites the
// incoming request to target the selected upstream origin and injects
// proxy-identification headers based on the configuration.
func (p *Proxy) director(req *http.Request) {
	target := p.selectOrigin()

	req.URL.Scheme = target.Scheme
	req.URL.Host = target.Host
	req.Host = target.Host

	// Preserve the original path; prepend the origin's base path if any.
	if target.Path != "" && target.Path != "/" {
		req.URL.Path = singleJoiningSlash(target.Path, req.URL.Path)
	}

	// Strip connection-hop headers that should not be forwarded.
	removeHopHeaders(req.Header)

	// Inject proxy headers based on config.
	if p.cfg.Proxy.Headers.AddXForwardedFor {
		clientIP := extractClientIP(req)
		if prior := req.Header.Get("X-Forwarded-For"); prior != "" {
			clientIP = prior + ", " + clientIP
		}
		req.Header.Set("X-Forwarded-For", clientIP)
	}

	if p.cfg.Proxy.Headers.AddXRealIP {
		req.Header.Set("X-Real-IP", extractClientIP(req))
	}

	if p.cfg.Proxy.Headers.AddXRequestID {
		requestID := observability.RequestIDFromContext(req.Context())
		if requestID == "" {
			requestID = observability.GenerateRequestID()
		}
		req.Header.Set(observability.RequestIDHeader, requestID)
	}
}

// proxyError is the JSON structure returned to clients when the proxy
// encounters an error communicating with an origin.
type proxyError struct {
	Error     string `json:"error"`
	Status    int    `json:"status"`
	RequestID string `json:"request_id,omitempty"`
	Timestamp string `json:"timestamp"`
}

// errorHandler is called when the upstream request fails. It writes a
// structured JSON 502 Bad Gateway response and logs the error.
func (p *Proxy) errorHandler(w http.ResponseWriter, r *http.Request, err error) {
	requestID := observability.RequestIDFromContext(r.Context())

	p.logger.Error("origin request failed",
		slog.String("error", err.Error()),
		slog.String("method", r.Method),
		slog.String("path", r.URL.Path),
		slog.String("request_id", requestID),
	)

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Proxy", "EdgeFlow")
	w.WriteHeader(http.StatusBadGateway)

	resp := proxyError{
		Error:     "Bad Gateway: upstream origin is unreachable",
		Status:    http.StatusBadGateway,
		RequestID: requestID,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}

	if encErr := json.NewEncoder(w).Encode(resp); encErr != nil {
		p.logger.Error("failed to write error response",
			slog.String("error", encErr.Error()),
			slog.String("request_id", requestID),
		)
	}
}

// modifyResponse annotates the origin's response with EdgeFlow-specific
// headers before it is sent to the client. It is called by the reverse proxy
// after a successful round-trip.
func (p *Proxy) modifyResponse(resp *http.Response) error {
	resp.Header.Set("X-Proxy", "EdgeFlow")

	// Calculate response time from the request start stored in context.
	if resp.Request != nil {
		requestID := observability.RequestIDFromContext(resp.Request.Context())
		if requestID != "" {
			resp.Header.Set(observability.RequestIDHeader, requestID)
		}
	}

	// X-Response-Time is set by the handler wrapper (see handler.go) because
	// we need to measure end-to-end time including handler overhead.

	return nil
}

// Origins returns the parsed upstream origin URLs. This is useful for health
// check routines and admin endpoints.
func (p *Proxy) Origins() []*url.URL {
	dst := make([]*url.URL, len(p.origins))
	copy(dst, p.origins)
	return dst
}

// Transport returns the HTTP transport used by the proxy. This can be useful
// for testing or metrics collection.
func (p *Proxy) Transport() *http.Transport {
	return p.transport
}

// ---------- helpers ----------

// extractClientIP returns the client's IP address from the request, stripping
// the port if present.
func extractClientIP(r *http.Request) string {
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		// RemoteAddr might not have a port (rare but possible).
		return r.RemoteAddr
	}
	return ip
}

// singleJoiningSlash joins a base path and a request path, ensuring exactly
// one slash between them.
func singleJoiningSlash(a, b string) string {
	aSlash := strings.HasSuffix(a, "/")
	bSlash := strings.HasPrefix(b, "/")
	switch {
	case aSlash && bSlash:
		return a + b[1:]
	case !aSlash && !bSlash:
		return a + "/" + b
	default:
		return a + b
	}
}

// hopHeaders lists HTTP headers that are meaningful only for a single
// transport-level connection and must not be forwarded by a proxy.
var hopHeaders = []string{
	"Connection",
	"Keep-Alive",
	"Proxy-Authenticate",
	"Proxy-Authorization",
	"Te",
	"Trailer",
	"Transfer-Encoding",
	"Upgrade",
}

// removeHopHeaders deletes hop-by-hop headers from h.
func removeHopHeaders(h http.Header) {
	for _, hdr := range hopHeaders {
		h.Del(hdr)
	}
}
