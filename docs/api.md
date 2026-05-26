# EdgeFlow API Reference

This document describes all HTTP endpoints exposed by EdgeFlow, including the
main proxy endpoints and the administration API.

---

## Table of Contents

- [Main Proxy (port 8080)](#main-proxy-port-8080)
  - [Health Check](#health-check)
  - [Proxy Pass-Through](#proxy-pass-through)
- [Admin API (port 9090)](#admin-api-port-9090)
  - [Admin Health](#admin-health)
  - [Cache Statistics](#cache-statistics)
  - [Cache Invalidation](#cache-invalidation)
  - [Request Traces](#request-traces)
  - [Prometheus Metrics](#prometheus-metrics)
- [Response Headers](#response-headers)
- [Error Responses](#error-responses)

---

## Main Proxy (port 8080)

### Health Check

Basic liveness probe — always returns 200 without touching upstream origins.

```
GET /health
```

**Response:**

```json
{
  "status": "ok",
  "timestamp": "2026-05-27T00:00:00Z",
  "version": "1.0.0"
}
```

**Example:**

```bash
curl -s http://localhost:8080/health | jq .
```

---

### Proxy Pass-Through

All requests not matching a built-in endpoint are forwarded to the configured
origin servers via the load balancer.

```
<ANY METHOD> /<path>
```

**Request Headers Injected by EdgeFlow:**

| Header            | Description                              |
|-------------------|------------------------------------------|
| `X-Forwarded-For` | Client IP (appended to existing chain)   |
| `X-Real-IP`       | Original client IP                       |
| `X-Request-ID`    | Unique request identifier (UUID format)  |

**Response Headers Added by EdgeFlow:**

| Header           | Description                                              |
|------------------|----------------------------------------------------------|
| `X-Proxy`        | Always `EdgeFlow`                                        |
| `X-Cache`        | `HIT`, `MISS`, or `BYPASS` (when caching is enabled)    |
| `X-Request-ID`   | Echo of the request ID                                   |
| `X-Response-Time`| End-to-end processing time (e.g. `1.234ms`)              |

**Example:**

```bash
# Simple proxy request
curl -i http://localhost:8080/api/v1/products

# Check cache status
curl -s -o /dev/null -w '%{http_code}' \
  -H "Accept: application/json" \
  http://localhost:8080/api/v1/products
```

---

## Admin API (port 9090)

The admin API runs on a separate port (default 9090) and must be enabled in
the configuration (`admin.enabled: true`). It provides operational endpoints
for monitoring and cache management.

### Admin Health

```
GET /health
```

**Response:**

```json
{
  "status": "healthy"
}
```

**Example:**

```bash
curl -s http://localhost:9090/health | jq .
```

---

### Cache Statistics

Returns a snapshot of cache performance metrics.

```
GET /admin/cache/stats
```

**Response:**

```json
{
  "hits": 15432,
  "misses": 2341,
  "entries": 847,
  "size_bytes": 4521984,
  "evictions": 153,
  "hit_ratio": 0.868
}
```

| Field        | Type    | Description                                  |
|-------------|---------|----------------------------------------------|
| `hits`       | integer | Total number of cache hits                   |
| `misses`     | integer | Total number of cache misses                 |
| `entries`    | integer | Current number of entries in cache           |
| `size_bytes` | integer | Current total memory used by cached bodies   |
| `evictions`  | integer | Total entries evicted by LRU policy          |
| `hit_ratio`  | float   | Ratio of hits to total lookups (0.0–1.0)     |

**Example:**

```bash
curl -s http://localhost:9090/admin/cache/stats | jq .
```

---

### Cache Invalidation

Remove cached entries by exact key, key prefix, or purge the entire cache.

```
POST /admin/cache/invalidate
Content-Type: application/json
```

#### Exact Key Invalidation

Remove a single cached entry by its exact cache key:

```json
{
  "type": "exact",
  "key": "GET:/api/v1/users"
}
```

**Example:**

```bash
curl -X POST http://localhost:9090/admin/cache/invalidate \
  -H "Content-Type: application/json" \
  -d '{"type": "exact", "key": "GET:/api/v1/users"}' | jq .
```

#### Prefix Invalidation

Remove all entries whose cache key starts with the given prefix:

```json
{
  "type": "prefix",
  "prefix": "GET:/api/v1/"
}
```

**Example:**

```bash
curl -X POST http://localhost:9090/admin/cache/invalidate \
  -H "Content-Type: application/json" \
  -d '{"type": "prefix", "prefix": "GET:/api/v1/"}' | jq .
```

#### Full Cache Purge

Remove all cached entries:

```json
{
  "type": "all"
}
```

**Example:**

```bash
curl -X POST http://localhost:9090/admin/cache/invalidate \
  -H "Content-Type: application/json" \
  -d '{"type": "all"}' | jq .
```

**Response (all types):**

```json
{
  "removed": 42
}
```

**Error Responses:**

| Status | Condition                                       |
|--------|-------------------------------------------------|
| 400    | Invalid JSON or missing required field          |
| 503    | Caching is disabled in configuration            |

---

### Request Traces

Returns the most recent request traces for debugging and observability.

```
GET /admin/traces[?n=<count>]
```

| Parameter | Type    | Default | Description                    |
|-----------|---------|---------|--------------------------------|
| `n`       | integer | 50      | Number of traces to return     |

**Response:**

```json
[
  {
    "request_id": "a1b2c3d4-e5f6-7890-abcd-ef1234567890",
    "method": "GET",
    "path": "/api/v1/products",
    "start_time": "2026-05-27T00:00:00.123Z",
    "duration": 4500000,
    "status_code": 200,
    "cache_status": "HIT",
    "origin": "primary"
  }
]
```

| Field          | Type    | Description                                  |
|---------------|---------|----------------------------------------------|
| `request_id`   | string  | Unique request identifier                    |
| `method`       | string  | HTTP method                                  |
| `path`         | string  | Request URL path                             |
| `start_time`   | string  | RFC 3339 timestamp of request receipt        |
| `duration`     | integer | Processing time in nanoseconds               |
| `status_code`  | integer | HTTP status code returned to client          |
| `cache_status` | string  | `HIT`, `MISS`, or `BYPASS`                   |
| `origin`       | string  | Name of the origin that handled the request  |
| `error`        | string  | Error message (if request failed)            |

**Example:**

```bash
# Get last 10 traces
curl -s "http://localhost:9090/admin/traces?n=10" | jq .

# Get default (50) traces
curl -s http://localhost:9090/admin/traces | jq .
```

---

### Prometheus Metrics

Standard Prometheus metrics endpoint, scraped by Prometheus or compatible
systems.

```
GET /metrics
```

**Available Metrics:**

| Metric                             | Type      | Labels                   | Description                          |
|------------------------------------|-----------|--------------------------|--------------------------------------|
| `edgeflow_requests_total`          | Counter   | method, status, route    | Total HTTP requests processed        |
| `edgeflow_request_duration_seconds`| Histogram | method, route            | Request latency distribution         |
| `edgeflow_cache_hits_total`        | Counter   | —                        | Total cache hits                     |
| `edgeflow_cache_misses_total`      | Counter   | —                        | Total cache misses                   |
| `edgeflow_cache_hit_ratio`         | Gauge     | —                        | Current hit ratio (0.0–1.0)          |
| `edgeflow_origin_errors_total`     | Counter   | origin                   | Errors from origin servers           |
| `edgeflow_active_connections`      | Gauge     | —                        | In-flight proxy connections          |
| `edgeflow_response_size_bytes`     | Histogram | method, route            | Response body size distribution      |

**Example:**

```bash
curl -s http://localhost:9090/metrics | grep edgeflow_
```

---

## Response Headers

EdgeFlow injects the following headers into all proxied responses:

| Header           | Value                 | Description                                 |
|------------------|-----------------------|---------------------------------------------|
| `X-Proxy`        | `EdgeFlow`            | Identifies the proxy                        |
| `X-Cache`        | `HIT`/`MISS`/`BYPASS` | Cache status (when caching enabled)        |
| `X-Request-ID`   | UUID string           | Request correlation ID                      |
| `X-Response-Time` | `N.NNNms`            | Total processing time in milliseconds       |
| `Content-Encoding`| `gzip`               | Present when compression is active          |
| `Vary`           | `Accept-Encoding`     | Present when compression middleware enabled |

---

## Error Responses

When EdgeFlow cannot reach an origin server, it returns a structured JSON
error with HTTP 502 Bad Gateway:

```json
{
  "error": "Bad Gateway: upstream origin is unreachable",
  "status": 502,
  "request_id": "a1b2c3d4-e5f6-7890-abcd-ef1234567890",
  "timestamp": "2026-05-27T00:00:00Z"
}
```

### Rate Limiting (429)

When a client exceeds the configured rate limit:

```
HTTP/1.1 429 Too Many Requests
Retry-After: 1
Content-Type: application/json

{
  "error": "rate limit exceeded"
}
```

### IP Blocked (403)

When a client's IP is on the blocklist or not on the allowlist:

```
HTTP/1.1 403 Forbidden
Content-Type: application/json

{
  "error": "access denied"
}
```
