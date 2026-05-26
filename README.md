<![CDATA[<div align="center">

# ⚡ EdgeFlow

**A production-style edge reverse proxy with CDN caching, intelligent load balancing, and observability.**

[![CI](https://github.com/anmolseth/edgeflow/actions/workflows/ci.yml/badge.svg)](https://github.com/anmolseth/edgeflow/actions/workflows/ci.yml)
[![Go Version](https://img.shields.io/badge/Go-1.23-00ADD8?logo=go&logoColor=white)](https://go.dev)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

---

*A high-performance edge infrastructure system that combines reverse proxying, CDN caching, intelligent routing, and observability to demonstrate real infrastructure engineering depth.*

</div>

## 🏗️ Architecture

```
Client → DNS / Router → Edge Node → Cache / Security / LB → Origin
```

```
┌──────────────────────────────────────────────────────┐
│                     Edge Node                         │
│                                                       │
│  ┌─────────────┐  ┌───────────┐  ┌───────────────┐   │
│  │   Security   │→│   Cache   │→│ Load Balancer  │   │
│  │  Rate Limit  │  │  In-mem   │  │  Round Robin   │   │
│  │  IP Filter   │  │  LRU/TTL  │  │  Least Conn    │   │
│  │  Validation  │  │           │  │  Health Check  │   │
│  └─────────────┘  └───────────┘  └───────┬───────┘   │
│                                           │           │
│  ┌───────────────────────────────────────┐│           │
│  │         Observability                  ││           │
│  │  Prometheus · slog · Tracing          ││           │
│  └───────────────────────────────────────┘│           │
└───────────────────────────────────────────┼──────────┘
                                            │
                              ┌─────────────┼─────────────┐
                              │             │             │
                         Origin A      Origin B      Origin C
```

## ✨ Features

### Reverse Proxy
- HTTP/1.1 request forwarding with connection pooling
- Keep-alive support for clients and upstreams
- Response streaming with chunked transfer encoding
- Header rewriting (X-Forwarded-For, X-Real-IP, X-Request-ID)
- Configurable timeouts and backpressure handling

### CDN Caching
- In-memory cache with LRU eviction
- TTL-based expiry with stale-while-revalidate
- Cache key normalization (method + host + path + query)
- ETag / If-None-Match conditional request support
- Cache invalidation by exact key or prefix
- `X-Cache: HIT/MISS` response headers

### Load Balancing
- Round-robin, least-connections, and weighted strategies
- Active and passive health checks
- Circuit breaker with configurable thresholds
- Automatic failover and recovery
- Retries with exponential backoff

### Security
- Token-bucket rate limiting per client IP
- IP allowlist / blocklist (CIDR support)
- Request body size limits
- Basic bot filtering
- Connection timeout enforcement

### Observability
- **Metrics**: Prometheus-compatible (`/metrics`)
  - Request count, latency percentiles (p50/p95/p99)
  - Cache hit/miss ratio, origin error rate, active connections
- **Logging**: Structured JSON logs via `slog`
- **Tracing**: Request ID propagation across the proxy chain

## 🚀 Quick Start

### Prerequisites

- [Go 1.23+](https://go.dev/dl/)
- [Docker](https://docs.docker.com/get-docker/) (optional, for containerized setup)

### Build & Run

```bash
# Clone the repository
git clone https://github.com/anmolseth/edgeflow.git
cd edgeflow

# Build
make build

# Run with default config
make run

# Or run directly
./bin/edgeflow -config configs/edgeflow.yaml
```

### Configuration

Copy the example config and customize:

```bash
cp configs/edgeflow.example.yaml configs/edgeflow.yaml
```

Key configuration sections:

```yaml
server:
  host: "0.0.0.0"
  port: 8080

origins:
  - name: "api-server"
    url: "http://localhost:3000"
    weight: 1

load_balancer:
  strategy: "round-robin"  # round-robin | least-connections | weighted
  health_check:
    enabled: true
    interval: 10s
    path: "/health"

cache:
  enabled: true
  max_entries: 10000
  default_ttl: 300s

security:
  rate_limit:
    enabled: true
    requests_per_second: 100
    burst_size: 200
```

See [edgeflow.example.yaml](configs/edgeflow.example.yaml) for the full annotated configuration.

### Docker

```bash
# Build Docker image
make docker-build

# Run with Docker Compose (multi-node setup)
docker-compose -f deployments/docker-compose.yaml up
```

## 🧪 Testing

```bash
# Run all tests
make test

# Run tests with coverage report
make test-cover

# Run linter
make lint
```

## 📊 Benchmarks

```bash
# Run wrk benchmark
wrk -t4 -c100 -d30s http://localhost:8080/

# Run k6 load test
k6 run benchmarks/k6/load-test.js
```

## 📁 Project Structure

```
edgeflow/
├── cmd/edgeflow/          # Application entry point
├── internal/
│   ├── proxy/             # Reverse proxy core (handler, transport, streaming)
│   ├── cache/             # In-memory cache with LRU eviction
│   ├── lb/                # Load balancer strategies & health checks
│   ├── security/          # Rate limiting, IP filtering, validation
│   ├── config/            # YAML configuration loader
│   ├── observability/     # Metrics, logging, tracing
│   ├── router/            # Global routing & path/host rules
│   └── admin/             # Admin API server
├── configs/               # Configuration files
├── deployments/           # Docker & Kubernetes manifests
├── benchmarks/            # Load test scripts & results
├── docs/                  # Architecture docs & diagrams
└── scripts/               # Development helper scripts
```

## 🗺️ Roadmap

- [x] **M1**: Basic Reverse Proxy — HTTP forwarding, connection pooling, streaming
- [ ] **M2**: Load Balancer — round-robin, least-conn, health checks, circuit breaker
- [ ] **M3**: Edge Cache — in-memory LRU, TTL, stale-while-revalidate
- [ ] **M4**: Security Layer — rate limiting, IP filtering, request validation
- [ ] **M5**: Observability — Prometheus metrics, structured logs, admin API
- [ ] **M6**: Multi-Node Setup — Docker Compose topology, global router
- [ ] **M7**: Benchmarks — wrk/k6 load tests, performance tuning
- [ ] **M8**: Advanced Features — consistent hashing, compression, TLS termination

## 🤝 Contributing

Contributions are welcome! Please see [CONTRIBUTING.md](CONTRIBUTING.md) for development setup and guidelines.

## 📄 License

This project is licensed under the MIT License — see the [LICENSE](LICENSE) file for details.

---

<div align="center">
  <sub>Built with ❤️ as a systems engineering project demonstrating real infrastructure depth.</sub>
</div>
]]>
