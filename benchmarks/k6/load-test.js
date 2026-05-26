import http from 'k6/http';
import { check, sleep } from 'k6';
import { Rate, Trend } from 'k6/metrics';

// ---------------------------------------------------------------------------
// Custom metrics
// ---------------------------------------------------------------------------

// cacheHitRate tracks the proportion of responses served from cache.
const cacheHitRate = new Rate('cache_hit_rate');

// responseTimeTrend tracks response-time distribution in milliseconds.
const responseTimeTrend = new Trend('response_time_ms', true);

// ---------------------------------------------------------------------------
// Configuration
// ---------------------------------------------------------------------------

const BASE_URL = __ENV.EDGEFLOW_URL || 'http://localhost:8080';

// Thresholds applied at the end of the run. The test is marked as failed
// when any threshold is breached.
export const options = {
  thresholds: {
    http_req_duration: ['p(95)<500', 'p(99)<1000'],   // p95 < 500ms, p99 < 1s
    http_req_failed:   ['rate<0.01'],                  // < 1% error rate
    cache_hit_rate:    ['rate>0.3'],                   // > 30% cache hits overall
  },

  scenarios: {
    // ----- Scenario 1: Cache HITs -----
    // Repeatedly fetch the same path so every request after the first should
    // be served from the in-memory cache.
    cache_hits: {
      executor: 'ramping-vus',
      startVUs: 1,
      stages: [
        { duration: '30s', target: 50 },   // ramp up
        { duration: '2m',  target: 50 },   // sustained load
        { duration: '30s', target: 0  },   // ramp down
      ],
      exec: 'cacheHitScenario',
      tags: { scenario: 'cache_hits' },
    },

    // ----- Scenario 2: Cache MISSes -----
    // Every request targets a unique path, guaranteeing a cache miss each time.
    cache_misses: {
      executor: 'ramping-vus',
      startVUs: 1,
      stages: [
        { duration: '30s', target: 50 },
        { duration: '2m',  target: 50 },
        { duration: '30s', target: 0  },
      ],
      exec: 'cacheMissScenario',
      startTime: '3m30s',               // start after cache_hits finishes
      tags: { scenario: 'cache_misses' },
    },

    // ----- Scenario 3: Mixed traffic -----
    // 70% cached paths, 30% unique paths — a realistic workload.
    mixed: {
      executor: 'ramping-vus',
      startVUs: 1,
      stages: [
        { duration: '30s', target: 50 },
        { duration: '2m',  target: 50 },
        { duration: '30s', target: 0  },
      ],
      exec: 'mixedScenario',
      startTime: '7m',
      tags: { scenario: 'mixed' },
    },

    // ----- Scenario 4: Rate-limit test -----
    // Short burst of traffic designed to trigger the rate limiter.
    rate_limit_test: {
      executor: 'constant-arrival-rate',
      rate: 500,                         // 500 req/s
      timeUnit: '1s',
      duration: '30s',
      preAllocatedVUs: 100,
      maxVUs: 200,
      exec: 'rateLimitScenario',
      startTime: '10m30s',
      tags: { scenario: 'rate_limit' },
    },
  },
};

// ---------------------------------------------------------------------------
// Cached paths — a small, fixed set that should stay hot in the cache.
// ---------------------------------------------------------------------------
const CACHED_PATHS = [
  '/',
  '/api/v1/products',
  '/api/v1/categories',
  '/about',
  '/static/style.css',
];

// ---------------------------------------------------------------------------
// Scenario functions
// ---------------------------------------------------------------------------

/** cacheHitScenario repeatedly GETs from the fixed set of cached paths. */
export function cacheHitScenario() {
  const path = CACHED_PATHS[Math.floor(Math.random() * CACHED_PATHS.length)];
  const res = http.get(`${BASE_URL}${path}`);

  const isHit = res.headers['X-Cache'] === 'HIT';
  cacheHitRate.add(isHit);
  responseTimeTrend.add(res.timings.duration);

  check(res, {
    'status is 200 or 304': (r) => r.status === 200 || r.status === 304,
    'has X-Cache header':   (r) => r.headers['X-Cache'] !== undefined,
    'response time < 500ms': (r) => r.timings.duration < 500,
  });

  sleep(0.1);
}

/** cacheMissScenario GETs a unique path every time, forcing cache misses. */
export function cacheMissScenario() {
  const uniquePath = `/api/v1/items/${Date.now()}-${__VU}-${__ITER}`;
  const res = http.get(`${BASE_URL}${uniquePath}`);

  const isHit = res.headers['X-Cache'] === 'HIT';
  cacheHitRate.add(isHit);
  responseTimeTrend.add(res.timings.duration);

  check(res, {
    'status is 200 or 502': (r) => r.status === 200 || r.status === 502,
    'cache is MISS':        (r) => r.headers['X-Cache'] === 'MISS' || r.headers['X-Cache'] === 'BYPASS',
    'response time < 1s':   (r) => r.timings.duration < 1000,
  });

  sleep(0.1);
}

/** mixedScenario sends 70% cached and 30% unique requests. */
export function mixedScenario() {
  let res;

  if (Math.random() < 0.7) {
    // Cached path.
    const path = CACHED_PATHS[Math.floor(Math.random() * CACHED_PATHS.length)];
    res = http.get(`${BASE_URL}${path}`);
  } else {
    // Unique path.
    const uniquePath = `/api/v1/dynamic/${Date.now()}-${__VU}-${__ITER}`;
    res = http.get(`${BASE_URL}${uniquePath}`);
  }

  const isHit = res.headers['X-Cache'] === 'HIT';
  cacheHitRate.add(isHit);
  responseTimeTrend.add(res.timings.duration);

  check(res, {
    'status is 2xx or 502': (r) => (r.status >= 200 && r.status < 300) || r.status === 502,
    'response time < 500ms': (r) => r.timings.duration < 500,
  });

  sleep(0.05);
}

/** rateLimitScenario fires rapid requests to test rate-limiting behaviour. */
export function rateLimitScenario() {
  const res = http.get(`${BASE_URL}/`);

  responseTimeTrend.add(res.timings.duration);

  check(res, {
    'status is 200 or 429': (r) => r.status === 200 || r.status === 429,
  });

  // Track how many requests are rate-limited.
  if (res.status === 429) {
    cacheHitRate.add(false);
  }
}

// ---------------------------------------------------------------------------
// Default function (used when running without --scenario)
// ---------------------------------------------------------------------------
export default function () {
  mixedScenario();
}
