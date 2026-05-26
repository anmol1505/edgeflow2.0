// Package proxy implements the core reverse-proxy logic for EdgeFlow,
// including transport configuration, request forwarding, streaming support,
// and handler composition.
package proxy

import (
	"crypto/tls"
	"net"
	"net/http"
	"time"

	"github.com/anmolseth/edgeflow/internal/config"
)

// NewTransport creates a production-tuned [http.Transport] based on the
// supplied [config.TransportConfig]. The transport is configured with
// connection pooling, keep-alive, and TLS settings suitable for a
// high-throughput reverse proxy.
//
// Callers should reuse the returned transport across requests; it is safe for
// concurrent use.
func NewTransport(cfg config.TransportConfig) *http.Transport {
	return &http.Transport{
		// DialContext configures TCP-level settings: connection timeout and
		// keep-alive probes.
		DialContext: (&net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,

		// Connection pool settings.
		MaxIdleConns:        cfg.MaxIdleConns,
		MaxIdleConnsPerHost: cfg.MaxIdleConnsPerHost,
		IdleConnTimeout:     cfg.IdleConnTimeout,

		// TLS settings.
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
		},
		TLSHandshakeTimeout: cfg.TLSHandshakeTimeout,

		// Response reading.
		ResponseHeaderTimeout: cfg.ResponseHeaderTimeout,

		// Allow HTTP/2 via h2c when available but keep HTTP/1.1 as baseline.
		ForceAttemptHTTP2: true,

		// Buffer sizes for high throughput.
		WriteBufferSize: 64 << 10, // 64 KB
		ReadBufferSize:  64 << 10, // 64 KB
	}
}
