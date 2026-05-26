// Package config provides configuration loading and validation for EdgeFlow.
//
// It supports YAML-based configuration files with sensible defaults for all
// settings. The configuration covers server parameters, origin definitions,
// proxy transport, caching, security, load balancing, and logging.
package config

import (
	"errors"
	"fmt"
	"os"
	"time"

	"gopkg.in/yaml.v3"
)

// Config is the top-level configuration for EdgeFlow. It aggregates all
// subsystem configurations and is typically loaded from a YAML file via [Load].
type Config struct {
	// Server configures the main listener (bind address, ports, timeouts).
	Server ServerConfig `yaml:"server"`

	// Admin configures the optional administration API endpoint.
	Admin AdminConfig `yaml:"admin"`

	// Origins lists the upstream servers that EdgeFlow proxies to.
	Origins []OriginConfig `yaml:"origins"`

	// Proxy controls transport-level settings and header manipulation.
	Proxy ProxyConfig `yaml:"proxy"`

	// Cache controls the in-memory response cache.
	Cache CacheConfig `yaml:"cache"`

	// Security configures rate limiting, IP filtering, and request-body limits.
	Security SecurityConfig `yaml:"security"`

	// LoadBalancer selects the balancing strategy and health-check parameters.
	LoadBalancer LoadBalancerConfig `yaml:"load_balancer"`

	// Logging controls log level and output format.
	Logging LoggingConfig `yaml:"logging"`
}

// ServerConfig defines the HTTP server's listener and timeout behaviour.
type ServerConfig struct {
	// Host is the interface address to bind to (e.g. "0.0.0.0" or "127.0.0.1").
	Host string `yaml:"host"`

	// Port is the TCP port the proxy listens on.
	Port int `yaml:"port"`

	// ReadTimeout is the maximum duration for reading the entire request,
	// including the body. A zero or negative value means no timeout.
	ReadTimeout time.Duration `yaml:"read_timeout"`

	// WriteTimeout is the maximum duration before timing out writes of the
	// response. A zero or negative value means no timeout.
	WriteTimeout time.Duration `yaml:"write_timeout"`

	// IdleTimeout is the maximum amount of time to wait for the next request
	// when keep-alives are enabled.
	IdleTimeout time.Duration `yaml:"idle_timeout"`
}

// AdminConfig controls the optional admin/metrics endpoint.
type AdminConfig struct {
	// Port is the TCP port the admin API listens on.
	Port int `yaml:"port"`

	// Enabled toggles the admin API on or off.
	Enabled bool `yaml:"enabled"`
}

// OriginConfig describes a single upstream origin server.
type OriginConfig struct {
	// Name is a human-readable label for this origin (used in logs/metrics).
	Name string `yaml:"name"`

	// URL is the base URL of the origin (e.g. "https://api.example.com").
	URL string `yaml:"url"`

	// Weight influences how much traffic this origin receives when using
	// weighted load-balancing strategies. Higher values receive more traffic.
	Weight int `yaml:"weight"`

	// MaxConnections limits the number of concurrent connections to this origin.
	// Zero means unlimited.
	MaxConnections int `yaml:"max_connections"`
}

// ProxyConfig bundles transport-level and header-manipulation settings.
type ProxyConfig struct {
	// Transport configures the underlying HTTP transport (connection pooling, timeouts).
	Transport TransportConfig `yaml:"transport"`

	// Headers controls which proxy-related headers are injected into upstream requests.
	Headers HeadersConfig `yaml:"headers"`
}

// TransportConfig tunes the HTTP transport used for upstream connections.
type TransportConfig struct {
	// MaxIdleConns controls the maximum number of idle (keep-alive) connections
	// across all origins.
	MaxIdleConns int `yaml:"max_idle_conns"`

	// MaxIdleConnsPerHost controls the maximum idle connections per-host.
	MaxIdleConnsPerHost int `yaml:"max_idle_conns_per_host"`

	// IdleConnTimeout is how long an idle connection remains in the pool before
	// being closed.
	IdleConnTimeout time.Duration `yaml:"idle_conn_timeout"`

	// TLSHandshakeTimeout is the maximum time allowed for a TLS handshake.
	TLSHandshakeTimeout time.Duration `yaml:"tls_handshake_timeout"`

	// ResponseHeaderTimeout is the maximum time to wait for response headers
	// after fully writing the request.
	ResponseHeaderTimeout time.Duration `yaml:"response_header_timeout"`
}

// HeadersConfig determines which proxy-identification headers are added to
// forwarded requests.
type HeadersConfig struct {
	// AddXForwardedFor appends the client IP to the X-Forwarded-For header.
	AddXForwardedFor bool `yaml:"add_x_forwarded_for"`

	// AddXRealIP sets the X-Real-IP header to the client's address.
	AddXRealIP bool `yaml:"add_x_real_ip"`

	// AddXRequestID generates and injects a unique X-Request-ID header.
	AddXRequestID bool `yaml:"add_x_request_id"`
}

// CacheConfig controls the in-memory HTTP response cache.
type CacheConfig struct {
	// Enabled toggles caching on or off.
	Enabled bool `yaml:"enabled"`

	// MaxEntries is the maximum number of cached responses.
	MaxEntries int `yaml:"max_entries"`

	// MaxMemoryMB is the soft memory cap for the cache in megabytes.
	MaxMemoryMB int `yaml:"max_memory_mb"`

	// DefaultTTL is the time-to-live applied to cached responses when the
	// origin does not supply explicit cache-control directives.
	DefaultTTL time.Duration `yaml:"default_ttl"`

	// StaleWhileRevalidate allows serving stale content for this duration
	// while a background revalidation is in progress.
	StaleWhileRevalidate time.Duration `yaml:"stale_while_revalidate"`
}

// SecurityConfig aggregates all security-related settings.
type SecurityConfig struct {
	// RateLimit configures per-client request rate limiting.
	RateLimit RateLimitConfig `yaml:"rate_limit"`

	// IPFilter configures IP-based allow/block lists.
	IPFilter IPFilterConfig `yaml:"ip_filter"`

	// MaxRequestBodySize is the maximum allowed request body size in bytes.
	// Zero means unlimited.
	MaxRequestBodySize int64 `yaml:"max_request_body_size"`
}

// RateLimitConfig defines per-client rate limiting parameters.
type RateLimitConfig struct {
	// Enabled toggles rate limiting on or off.
	Enabled bool `yaml:"enabled"`

	// RequestsPerSecond is the sustained rate limit.
	RequestsPerSecond int `yaml:"requests_per_second"`

	// BurstSize is the maximum burst above the sustained rate.
	BurstSize int `yaml:"burst_size"`
}

// IPFilterConfig defines IP-based request filtering.
type IPFilterConfig struct {
	// Enabled toggles IP filtering on or off.
	Enabled bool `yaml:"enabled"`

	// Allowlist contains CIDRs or IPs that are explicitly permitted.
	Allowlist []string `yaml:"allowlist"`

	// Blocklist contains CIDRs or IPs that are explicitly denied.
	Blocklist []string `yaml:"blocklist"`
}

// LoadBalancerConfig selects the load-balancing strategy and health-check behaviour.
type LoadBalancerConfig struct {
	// Strategy is the load-balancing algorithm (e.g. "round_robin", "weighted", "random").
	Strategy string `yaml:"strategy"`

	// HealthCheck configures active health checking of origins.
	HealthCheck HealthCheckConfig `yaml:"health_check"`
}

// HealthCheckConfig defines how EdgeFlow probes origins for liveness.
type HealthCheckConfig struct {
	// Enabled toggles health checking on or off.
	Enabled bool `yaml:"enabled"`

	// Interval is the time between consecutive health check probes.
	Interval time.Duration `yaml:"interval"`

	// Timeout is the maximum duration for a single health check request.
	Timeout time.Duration `yaml:"timeout"`

	// UnhealthyThreshold is the number of consecutive failures before an origin
	// is marked unhealthy.
	UnhealthyThreshold int `yaml:"unhealthy_threshold"`

	// HealthyThreshold is the number of consecutive successes before an origin
	// is marked healthy again.
	HealthyThreshold int `yaml:"healthy_threshold"`

	// Path is the HTTP path used for health check requests (e.g. "/healthz").
	Path string `yaml:"path"`
}

// LoggingConfig controls EdgeFlow's structured logging output.
type LoggingConfig struct {
	// Level sets the minimum log level ("debug", "info", "warn", "error").
	Level string `yaml:"level"`

	// Format selects the log output format ("json" or "text").
	Format string `yaml:"format"`
}

// DefaultConfig returns a Config populated with sensible production defaults.
// Callers typically merge a loaded YAML file on top of these defaults.
func DefaultConfig() *Config {
	return &Config{
		Server: ServerConfig{
			Host:         "0.0.0.0",
			Port:         8080,
			ReadTimeout:  30 * time.Second,
			WriteTimeout: 30 * time.Second,
			IdleTimeout:  120 * time.Second,
		},
		Admin: AdminConfig{
			Port:    9090,
			Enabled: false,
		},
		Proxy: ProxyConfig{
			Transport: TransportConfig{
				MaxIdleConns:          100,
				MaxIdleConnsPerHost:   10,
				IdleConnTimeout:       90 * time.Second,
				TLSHandshakeTimeout:   10 * time.Second,
				ResponseHeaderTimeout: 30 * time.Second,
			},
			Headers: HeadersConfig{
				AddXForwardedFor: true,
				AddXRealIP:       true,
				AddXRequestID:    true,
			},
		},
		Cache: CacheConfig{
			Enabled:              false,
			MaxEntries:           10000,
			MaxMemoryMB:          256,
			DefaultTTL:           5 * time.Minute,
			StaleWhileRevalidate: 60 * time.Second,
		},
		Security: SecurityConfig{
			RateLimit: RateLimitConfig{
				Enabled:           false,
				RequestsPerSecond: 100,
				BurstSize:         200,
			},
			IPFilter: IPFilterConfig{
				Enabled: false,
			},
			MaxRequestBodySize: 10 << 20, // 10 MB
		},
		LoadBalancer: LoadBalancerConfig{
			Strategy: "round_robin",
			HealthCheck: HealthCheckConfig{
				Enabled:            true,
				Interval:           10 * time.Second,
				Timeout:            5 * time.Second,
				UnhealthyThreshold: 3,
				HealthyThreshold:   2,
				Path:               "/health",
			},
		},
		Logging: LoggingConfig{
			Level:  "info",
			Format: "json",
		},
	}
}

// Load reads a YAML configuration file from path and returns a fully populated
// Config. Fields not present in the file retain their default values from
// [DefaultConfig]. The returned Config is validated before being returned.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("config: reading file %q: %w", path, err)
	}

	cfg := DefaultConfig()
	if err := yaml.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("config: parsing YAML from %q: %w", path, err)
	}

	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("config: validation failed: %w", err)
	}

	return cfg, nil
}

// Validate checks the Config for logical errors and missing required fields.
// It returns a combined error describing all problems found.
func (c *Config) Validate() error {
	var errs []error

	// At least one origin is required.
	if len(c.Origins) == 0 {
		errs = append(errs, errors.New("at least one origin must be configured"))
	}

	for i, o := range c.Origins {
		if o.Name == "" {
			errs = append(errs, fmt.Errorf("origin[%d]: name is required", i))
		}
		if o.URL == "" {
			errs = append(errs, fmt.Errorf("origin[%d] (%s): url is required", i, o.Name))
		}
		if o.Weight < 0 {
			errs = append(errs, fmt.Errorf("origin[%d] (%s): weight must be non-negative", i, o.Name))
		}
	}

	// Server port must be in a valid range.
	if c.Server.Port < 1 || c.Server.Port > 65535 {
		errs = append(errs, fmt.Errorf("server.port must be between 1 and 65535, got %d", c.Server.Port))
	}

	// Validate load-balancer strategy.
	// Accept both kebab-case (YAML convention) and snake_case (internal convention).
	switch c.LoadBalancer.Strategy {
	case "round_robin", "round-robin",
		"weighted",
		"random",
		"least_connections", "least-connections":
		// valid
	default:
		errs = append(errs, fmt.Errorf("load_balancer.strategy %q is not supported", c.LoadBalancer.Strategy))
	}

	// Validate logging level.
	switch c.Logging.Level {
	case "debug", "info", "warn", "error":
		// valid
	default:
		errs = append(errs, fmt.Errorf("logging.level %q is not valid (use debug, info, warn, or error)", c.Logging.Level))
	}

	// Validate logging format.
	switch c.Logging.Format {
	case "json", "text":
		// valid
	default:
		errs = append(errs, fmt.Errorf("logging.format %q is not valid (use json or text)", c.Logging.Format))
	}

	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	return nil
}
