# EdgeFlow Architecture

EdgeFlow is a production-grade edge proxy and CDN reverse-proxy written in Go.
It sits between clients and upstream origin servers, providing caching, load
balancing, security enforcement, observability, and request manipulation.

---

## System Overview

```
                    ┌────────────────────────────────────┐
                    │             Clients                 │
                    └──────────────┬─────────────────────┘
                                   │
                                   ▼
                    ┌────────────────────────────────────┐
                    │          EdgeFlow Proxy             │
                    │                                    │
                    │  ┌──────────┐  ┌────────────────┐  │
                    │  │ Security │→ │     Cache       │  │
                    │  │  Layer   │  │   (in-memory)   │  │
                    │  └──────────┘  └───────┬────────┘  │
                    │                        │           │
                    │  ┌──────────┐  ┌───────▼────────┐  │
                    │  │  Router  │→ │ Load Balancer   │  │
                    │  └──────────┘  └───────┬────────┘  │
                    │                        │           │
                    │  ┌──────────────────────▼────────┐  │
                    │  │   Reverse Proxy (httputil)    │  │
                    │  └──────────────────────┬────────┘  │
                    │                        │           │
                    │  ┌──────────────────────▼────────┐  │
                    │  │     Observability / Metrics   │  │
                    │  └──────────────────────────────┘  │
                    └──────────────┬─────────────────────┘
                                   │
                    ┌──────────────▼─────────────────────┐
                    │        Origin Servers               │
                    │  ┌─────────┐ ┌─────────┐ ┌───────┐ │
                    │  │ Origin1 │ │ Origin2 │ │ ...   │ │
                    │  └─────────┘ └─────────┘ └───────┘ │
                    └────────────────────────────────────┘
```

---

## Request Lifecycle

```mermaid
sequenceDiagram
    participant C as Client
    participant S as Security
    participant Ca as Cache
    participant R as Router
    participant LB as Load Balancer
    participant P as Reverse Proxy
    participant O as Origin

    C->>S: HTTP Request
    S->>S: IP filter / Rate limit / Body validation
    alt Blocked
        S-->>C: 403 / 429
    end
    S->>Ca: Forward request
    Ca->>Ca: Lookup cache key
    alt Cache HIT
        Ca-->>C: 200 (X-Cache: HIT)
    end
    Ca->>R: Cache MISS
    R->>R: Match routing rules
    R->>LB: Select backend
    LB->>LB: Round-robin / Weighted / Least-conn
    LB->>P: Route to origin
    P->>O: Forward request
    O-->>P: Response
    P->>Ca: Store in cache (if cacheable)
    P-->>C: Response (X-Cache: MISS)
```

---

## Component Descriptions

### Proxy (`internal/proxy`)

The core reverse-proxy engine built on `net/http/httputil.ReverseProxy`. Key
responsibilities:

| File               | Purpose                                             |
|--------------------|-----------------------------------------------------|
| `proxy.go`         | Director, error handler, response modifier           |
| `transport.go`     | Production-tuned `http.Transport` with TLS & pooling |
| `handler.go`       | Middleware chain composition and `/health` endpoint  |
| `streaming.go`     | `FlushWriter` for chunked/streaming responses        |
| `compression.go`   | Gzip compression middleware with pooled writers      |
| `rewriter.go`      | Header add/set/remove/rename rewrite engine          |

### Cache (`internal/cache`)

In-memory LRU response cache with TTL-based expiry and stale-while-revalidate
support.

- **Entry count limit** and **memory limit** (configurable).
- **LRU eviction** — least-recently-used entries are evicted first.
- **Prefix invalidation** — purge all entries matching a key prefix.
- **Conditional requests** — `ETag` / `If-None-Match` support (304 responses).
- **X-Cache header** — `HIT`, `MISS`, or `BYPASS` on every response.
- Thread-safe via `sync.RWMutex` with atomic counters for hot-path stats.

### Load Balancer (`internal/lb`)

Pluggable load-balancing strategies:

| Strategy             | Description                                          |
|----------------------|------------------------------------------------------|
| `round_robin`        | Simple round-robin across healthy origins            |
| `weighted`           | Weighted round-robin based on origin weight          |
| `least_connections`  | Routes to the origin with fewest active connections  |

Features:
- **Active health checking** — periodic HTTP probes to `/health` (configurable).
- **Passive health tracking** — success/failure reporting from real traffic.
- **Circuit breaking** — configurable unhealthy/healthy thresholds.
- **Connection limiting** — per-origin `MaxConnections` cap.

### Security (`internal/security`)

Defence-in-depth middleware stack:

- **Rate Limiting** — token-bucket per-client rate limiter (`429 Too Many Requests`).
- **IP Filtering** — CIDR-based allowlists and blocklists (`403 Forbidden`).
- **Request Validation** — maximum body size enforcement.
- All middleware is composable and can be selectively enabled via configuration.

### Observability (`internal/observability`)

- **Structured Logging** — `slog`-based JSON/text logging with request IDs.
- **Request Tracing** — ring-buffer tracer capturing recent request metadata.
- **Prometheus Metrics** — counters, histograms, and gauges for requests,
  latency, cache performance, and active connections.

### Router (`internal/router`)

Multi-node request routing:

- Priority-ordered rules evaluated top-to-bottom.
- Hostname matching: exact and wildcard (`*.example.com`).
- Path prefix matching.
- HTTP method filtering.
- Matched rules are stored in request context for downstream inspection.

### Admin (`internal/admin`)

Administration API (runs on a separate port):

- `GET  /health` — admin server health check.
- `GET  /admin/cache/stats` — cache statistics (hits, misses, ratio).
- `POST /admin/cache/invalidate` — cache invalidation (exact, prefix, all).
- `GET  /admin/traces` — recent request traces.
- Prometheus `/metrics` endpoint.

---

## Configuration Reference

EdgeFlow is configured via a YAML file (default: `configs/edgeflow.yaml`).
All settings have sensible defaults defined in `config.DefaultConfig()`.

### Top-Level Sections

```yaml
server:                    # HTTP listener settings
  host: "0.0.0.0"
  port: 8080
  read_timeout: 30s
  write_timeout: 30s
  idle_timeout: 120s

admin:                     # Admin API
  enabled: true
  port: 9090

origins:                   # Upstream servers
  - name: "primary"
    url: "https://origin1.example.com"
    weight: 3
    max_connections: 100
  - name: "secondary"
    url: "https://origin2.example.com"
    weight: 1

proxy:                     # Transport & header settings
  transport:
    max_idle_conns: 100
    max_idle_conns_per_host: 10
    idle_conn_timeout: 90s
    tls_handshake_timeout: 10s
    response_header_timeout: 30s
  headers:
    add_x_forwarded_for: true
    add_x_real_ip: true
    add_x_request_id: true

cache:                     # Response cache
  enabled: true
  max_entries: 10000
  max_memory_mb: 256
  default_ttl: 5m
  stale_while_revalidate: 60s

security:                  # Security settings
  rate_limit:
    enabled: true
    requests_per_second: 100
    burst_size: 200
  ip_filter:
    enabled: false
    allowlist: []
    blocklist: []
  max_request_body_size: 10485760   # 10 MB

load_balancer:             # Load-balancing configuration
  strategy: "round_robin"   # round_robin | weighted | least_connections
  health_check:
    enabled: true
    interval: 10s
    timeout: 5s
    unhealthy_threshold: 3
    healthy_threshold: 2
    path: "/health"

logging:                   # Structured logging
  level: "info"            # debug | info | warn | error
  format: "json"           # json | text
```

---

## API Reference

See [docs/api.md](api.md) for the complete API reference with request/response
examples.

---

## Deployment Guide

### Docker

Build the EdgeFlow image:

```bash
docker build -t edgeflow:latest -f deployments/Dockerfile .
```

Run with a custom config:

```bash
docker run -p 8080:8080 -p 9090:9090 \
  -v $(pwd)/configs/edgeflow.yaml:/etc/edgeflow/edgeflow.yaml \
  edgeflow:latest
```

### Docker Compose

The project includes a Docker Compose file for local development with
Prometheus monitoring:

```bash
cd deployments
docker-compose up -d
```

This starts:

| Service      | Port  | Description               |
|-------------|-------|---------------------------|
| EdgeFlow    | 8080  | Main proxy                |
| Admin API   | 9090  | Admin + Prometheus metrics|
| Prometheus  | 9091  | Metrics scraping          |

### Binary

Build and run directly:

```bash
make build
./bin/edgeflow -config configs/edgeflow.yaml
```

---

## Directory Structure

```
edgeflow/
├── cmd/edgeflow/          # Application entrypoint
├── configs/               # YAML configuration files
├── deployments/           # Docker & Docker Compose files
├── benchmarks/            # Load testing scripts (k6, wrk)
│   ├── k6/                # k6 test scenarios
│   ├── wrk/               # wrk Lua scripts
│   └── results/           # Benchmark output (gitignored contents)
├── docs/                  # Documentation
├── internal/              # Private application packages
│   ├── admin/             # Admin API server & handlers
│   ├── cache/             # In-memory LRU cache
│   ├── config/            # YAML config loading & validation
│   ├── lb/                # Load balancer strategies & health checks
│   ├── observability/     # Logging, metrics, tracing
│   ├── proxy/             # Core reverse proxy engine
│   ├── router/            # Multi-node request router
│   └── security/          # Rate limiting, IP filter, validation
├── scripts/               # Utility scripts
├── go.mod
├── go.sum
├── Makefile
└── README.md
```
