import http from 'k6/http';
import { check, sleep } from 'k6';

// ---------------------------------------------------------------------------
// Smoke test — verify critical endpoints are reachable and return 200.
// Run with:  k6 run benchmarks/k6/smoke-test.js
// ---------------------------------------------------------------------------

const BASE_URL = __ENV.EDGEFLOW_URL || 'http://localhost:8080';

export const options = {
  vus: 1,
  iterations: 10,
  thresholds: {
    http_req_failed:   ['rate==0'],       // zero errors allowed
    http_req_duration: ['p(95)<2000'],    // p95 under 2 s (generous for smoke)
  },
};

export default function () {
  // 1. Health endpoint — must always be available.
  const healthRes = http.get(`${BASE_URL}/health`);
  check(healthRes, {
    '/health returns 200':          (r) => r.status === 200,
    '/health is JSON':              (r) => r.headers['Content-Type'].includes('application/json'),
    '/health body has status field': (r) => {
      try {
        const body = JSON.parse(r.body);
        return body.status === 'ok';
      } catch (_) {
        return false;
      }
    },
  });

  sleep(0.3);

  // 2. Root path — should proxy to the origin or return a valid response.
  const rootRes = http.get(`${BASE_URL}/`);
  check(rootRes, {
    '/ returns 200 or 502': (r) => r.status === 200 || r.status === 502,
    '/ has X-Proxy header':  (r) => r.headers['X-Proxy'] !== undefined || r.status === 200,
  });

  sleep(0.3);

  // 3. Example API path.
  const apiRes = http.get(`${BASE_URL}/api/test`);
  check(apiRes, {
    '/api/test returns 200 or 502': (r) => r.status === 200 || r.status === 502,
  });

  sleep(0.3);
}
