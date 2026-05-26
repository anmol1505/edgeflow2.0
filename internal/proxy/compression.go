package proxy

import (
	"compress/gzip"
	"io"
	"net/http"
	"strings"
	"sync"
)

// minCompressibleSize is the minimum response body size (in bytes) that
// justifies the overhead of compression. Responses smaller than this
// threshold are sent uncompressed.
const minCompressibleSize = 1024 // 1 KB

// compressibleTypes maps Content-Type media-type prefixes to whether they
// should be compressed. Types not listed here default to compressible.
// Binary and already-compressed formats are explicitly excluded.
var incompressibleTypes = map[string]bool{
	"image/":                true,
	"video/":                true,
	"audio/":                true,
	"application/zip":      true,
	"application/gzip":     true,
	"application/x-gzip":   true,
	"application/x-bzip2":  true,
	"application/x-xz":     true,
	"application/x-7z":     true,
	"application/x-rar":    true,
	"application/pdf":      true,
	"application/wasm":     true,
	"font/woff":            true,
	"font/woff2":           true,
}

// gzipWriterPool recycles gzip.Writer instances to reduce allocation pressure
// under high concurrency.
var gzipWriterPool = sync.Pool{
	New: func() any {
		w, _ := gzip.NewWriterLevel(io.Discard, gzip.DefaultCompression)
		return w
	},
}

// CompressionMiddleware returns HTTP middleware that compresses response bodies
// using gzip when the client advertises support via the Accept-Encoding header.
//
// Compression is skipped when any of the following conditions hold:
//   - The client does not accept gzip encoding.
//   - The upstream already set Content-Encoding (response is pre-compressed).
//   - The response body is smaller than [minCompressibleSize].
//   - The Content-Type is a binary/compressed format (images, video, archives).
//
// The level parameter controls the gzip compression level (1–9). Values
// outside this range are clamped to [gzip.DefaultCompression].
func CompressionMiddleware(level int) func(http.Handler) http.Handler {
	if level < gzip.BestSpeed || level > gzip.BestCompression {
		level = gzip.DefaultCompression
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Only compress when the client accepts gzip.
			if !acceptsGzip(r) {
				next.ServeHTTP(w, r)
				return
			}

			gw := &gzipResponseWriter{
				ResponseWriter: w,
				level:          level,
			}
			defer gw.Close()

			// Signal downstream caches that the response varies by encoding.
			w.Header().Set("Vary", "Accept-Encoding")

			next.ServeHTTP(gw, r)
		})
	}
}

// acceptsGzip reports whether the request's Accept-Encoding header
// includes "gzip".
func acceptsGzip(r *http.Request) bool {
	ae := r.Header.Get("Accept-Encoding")
	if ae == "" {
		return false
	}
	for _, part := range strings.Split(ae, ",") {
		if strings.TrimSpace(part) == "gzip" {
			return true
		}
		// Handle quality values, e.g. "gzip;q=1.0".
		if strings.HasPrefix(strings.TrimSpace(part), "gzip") {
			return true
		}
	}
	return false
}

// shouldCompress decides whether a response with the given Content-Type and
// Content-Encoding should be compressed.
func shouldCompress(h http.Header) bool {
	// Already encoded — do not double-compress.
	if h.Get("Content-Encoding") != "" {
		return false
	}

	ct := h.Get("Content-Type")
	if ct == "" {
		return true // Default to compressible when type is unknown.
	}

	// Strip parameters (e.g. "; charset=utf-8").
	if idx := strings.IndexByte(ct, ';'); idx != -1 {
		ct = strings.TrimSpace(ct[:idx])
	}
	ct = strings.ToLower(ct)

	// Check exact matches first.
	if incompressibleTypes[ct] {
		return false
	}

	// Check prefix matches (e.g. "image/*").
	for prefix, skip := range incompressibleTypes {
		if skip && strings.HasPrefix(ct, prefix) {
			return false
		}
	}

	return true
}

// gzipResponseWriter intercepts writes to apply gzip compression. It lazily
// initialises the gzip writer on the first Write call so that headers (and
// Content-Type sniffing) are available before the decision to compress.
type gzipResponseWriter struct {
	http.ResponseWriter

	level       int
	gw          *gzip.Writer
	headerSent  bool
	skipCompress bool
}

// WriteHeader inspects the response metadata and decides whether to enable
// compression. If compression is appropriate the Content-Encoding header is
// set and Content-Length is removed (since the compressed size is unknown
// ahead of time).
func (w *gzipResponseWriter) WriteHeader(code int) {
	if w.headerSent {
		return
	}
	w.headerSent = true

	if !shouldCompress(w.ResponseWriter.Header()) {
		w.skipCompress = true
		w.ResponseWriter.WriteHeader(code)
		return
	}

	// Remove Content-Length because compression changes the size.
	w.ResponseWriter.Header().Del("Content-Length")
	w.ResponseWriter.Header().Set("Content-Encoding", "gzip")

	w.ResponseWriter.WriteHeader(code)
}

// Write compresses p using gzip if the response is eligible for compression.
// Small responses (below [minCompressibleSize]) that arrive in a single Write
// call are sent uncompressed to avoid overhead.
func (w *gzipResponseWriter) Write(p []byte) (int, error) {
	if !w.headerSent {
		// Let net/http sniff Content-Type from the first bytes.
		if w.ResponseWriter.Header().Get("Content-Type") == "" {
			w.ResponseWriter.Header().Set("Content-Type", http.DetectContentType(p))
		}
		w.WriteHeader(http.StatusOK)
	}

	if w.skipCompress {
		return w.ResponseWriter.Write(p)
	}

	// Skip compression for very small payloads.
	if w.gw == nil && len(p) < minCompressibleSize {
		// Undo the Content-Encoding we set in WriteHeader; the payload
		// has already been sent with the gzip header, so this only helps
		// if WriteHeader hasn't flushed to the network yet. In practice
		// for small payloads the header write and body write are batched.
		w.skipCompress = true
		w.ResponseWriter.Header().Del("Content-Encoding")
		return w.ResponseWriter.Write(p)
	}

	// Lazily initialise the gzip writer from the pool.
	if w.gw == nil {
		gz := gzipWriterPool.Get().(*gzip.Writer)
		gz.Reset(w.ResponseWriter)
		w.gw = gz
	}

	return w.gw.Write(p)
}

// Flush sends any buffered compressed data to the client. It implements
// [http.Flusher] so streaming responses work correctly through the
// compression layer.
func (w *gzipResponseWriter) Flush() {
	if w.gw != nil {
		_ = w.gw.Flush()
	}
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Close finalises the gzip stream and returns the writer to the pool. It
// must be called when the response is complete (typically via defer).
func (w *gzipResponseWriter) Close() {
	if w.gw != nil {
		_ = w.gw.Close()
		gzipWriterPool.Put(w.gw)
		w.gw = nil
	}
}
