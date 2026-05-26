package proxy

import (
	"log/slog"
	"net/http"
)

// RewriteType enumerates the supported header rewrite operations.
type RewriteType int

const (
	// RewriteAdd appends a value to a header. If the header already exists
	// the new value is added alongside existing values.
	RewriteAdd RewriteType = iota

	// RewriteSet replaces any existing header values with a single new value.
	RewriteSet

	// RewriteRemove deletes the header entirely.
	RewriteRemove

	// RewriteRename moves a header's values to a new header name, deleting
	// the original. If Target is empty the rule is a no-op.
	RewriteRename
)

// String returns a human-readable label for the rewrite type.
func (rt RewriteType) String() string {
	switch rt {
	case RewriteAdd:
		return "add"
	case RewriteSet:
		return "set"
	case RewriteRemove:
		return "remove"
	case RewriteRename:
		return "rename"
	default:
		return "unknown"
	}
}

// RewriteRule defines a single header rewrite operation.
type RewriteRule struct {
	// Type specifies the operation: add, set, remove, or rename.
	Type RewriteType

	// Header is the name of the header to operate on.
	Header string

	// Value is the header value to use for add and set operations.
	// Ignored for remove and rename.
	Value string

	// Target is the destination header name for rename operations.
	// Ignored for add, set, and remove.
	Target string
}

// Rewriter applies a set of header rewrite rules to HTTP requests and
// responses. It is safe for concurrent use because the rule slices are
// read-only after construction.
type Rewriter struct {
	requestRules  []RewriteRule
	responseRules []RewriteRule
	logger        *slog.Logger
}

// NewRewriter creates a Rewriter that will apply requestRules to incoming
// requests and responseRules to outgoing responses. Either slice may be nil
// if no rules are needed for that direction. The logger is optional; pass
// nil to disable rewrite logging.
func NewRewriter(requestRules, responseRules []RewriteRule, logger *slog.Logger) *Rewriter {
	if logger == nil {
		logger = slog.Default()
	}
	return &Rewriter{
		requestRules:  requestRules,
		responseRules: responseRules,
		logger:        logger.With(slog.String("component", "rewriter")),
	}
}

// RewriteRequest applies the configured request rules to r's headers in order.
func (rw *Rewriter) RewriteRequest(r *http.Request) {
	for _, rule := range rw.requestRules {
		applyRule(r.Header, rule)
	}
}

// RewriteResponse applies the configured response rules to resp's headers in
// order. It returns nil; the error return is provided for use as a
// [httputil.ReverseProxy] ModifyResponse callback.
func (rw *Rewriter) RewriteResponse(resp *http.Response) error {
	for _, rule := range rw.responseRules {
		applyRule(resp.Header, rule)
	}
	return nil
}

// Middleware returns HTTP middleware that applies the request rules before
// passing the request downstream and the response rules when the response
// is written. This is an alternative to calling RewriteRequest/
// RewriteResponse manually in the proxy's director and modifyResponse hooks.
func (rw *Rewriter) Middleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Apply request rules.
			rw.RewriteRequest(r)

			// Wrap the response writer to apply response rules.
			rww := &rewriteResponseWriter{
				ResponseWriter: w,
				rules:          rw.responseRules,
				headerWritten:  false,
			}

			next.ServeHTTP(rww, r)
		})
	}
}

// applyRule mutates h according to rule.
func applyRule(h http.Header, rule RewriteRule) {
	if rule.Header == "" {
		return
	}

	switch rule.Type {
	case RewriteAdd:
		h.Add(rule.Header, rule.Value)

	case RewriteSet:
		h.Set(rule.Header, rule.Value)

	case RewriteRemove:
		h.Del(rule.Header)

	case RewriteRename:
		if rule.Target == "" {
			return
		}
		vals := h.Values(rule.Header)
		if len(vals) == 0 {
			return
		}
		h.Del(rule.Header)
		for _, v := range vals {
			h.Add(rule.Target, v)
		}
	}
}

// rewriteResponseWriter intercepts WriteHeader to apply response rewrite
// rules before headers are flushed to the client.
type rewriteResponseWriter struct {
	http.ResponseWriter
	rules         []RewriteRule
	headerWritten bool
}

// WriteHeader applies response rewrite rules, then delegates to the
// underlying writer.
func (w *rewriteResponseWriter) WriteHeader(code int) {
	if !w.headerWritten {
		w.headerWritten = true
		for _, rule := range w.rules {
			applyRule(w.ResponseWriter.Header(), rule)
		}
	}
	w.ResponseWriter.WriteHeader(code)
}

// Write ensures headers (with rewrites) are sent before writing body bytes.
func (w *rewriteResponseWriter) Write(b []byte) (int, error) {
	if !w.headerWritten {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(b)
}

// Flush implements [http.Flusher] by delegating to the underlying writer.
func (w *rewriteResponseWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
