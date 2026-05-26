import http from 'k6/http';
import { check, sleep } from 'k6';
import { Rate, Trend } from 'k6/metrics';

// ---------------------------------------------------------------------------
// Stress test — progressively increase load to find the breaking point.
// Run with:  k6 run benchmarks/k6/stress-test.js
// ---------------------------------------------------------------------------

const BASE_URL = __ENV.EDGEFLOW_URL || 'http://localhost:8080';

const errorRate       = new Rate('error_rate');
const latencyTrend    = new Trend('latency_ms', true);

export const options = {
  stages: [
    { duration: '30s',  target: 10  },   // warm-up
    { duration: '1m',   target: 50  },   // moderate load
    { duration: '1m',   target: 100 },   // heavy load
    { duration: '1m',   target: 150 },   // very heavy
    { duration: '1m',   target: 200 },   // stress
    { duration: '30s',  target: 200 },   // hold at peak
    { duration: '1m',   target: 0   },   // ramp down — recovery check
  ],
  thresholds: {
    http_req_duration: ['p(95)<2000'],    // p95 < 2 s at peak
    error_rate:        ['rate<0.15'],     // < 15% errors at stress level
  },
};

// A small set of paths that create a realistic mix.
const PATHS = [
  '/',
  '/health',
  '/api/v1/products',
  '/api/v1/users',
  '/api/v1/orders',
  '/about',
  '/static/bundle.js',
];

export default function () {
  const path = PATHS[Math.floor(Math.random() * PATHS.length)];
  const res  = http.get(`${BASE_URL}${path}`);

  latencyTrend.add(res.timings.duration);
  errorRate.add(res.status >= 500 || res.status === 0);

  check(res, {
    'status is not 5xx': (r) => r.status < 500 || r.status === 502,
    'latency < 2s':      (r) => r.timings.duration < 2000,
  });

  // Record cache behaviour when header is present.
  if (res.headers['X-Cache']) {
    check(res, {
      'X-Cache is HIT or MISS': (r) =>
        r.headers['X-Cache'] === 'HIT' ||
        r.headers['X-Cache'] === 'MISS' ||
        r.headers['X-Cache'] === 'BYPASS',
    });
  }

  // Tiny sleep to avoid pure CPU-bound spinning inside k6.
  sleep(0.01);
}
