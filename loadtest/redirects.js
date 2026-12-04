import http from 'k6/http';
import { check } from 'k6';

const baseURL = __ENV.BASE_URL || 'http://localhost:8080';
const targetRPS = Number(__ENV.TARGET_RPS || 100);
const duration = __ENV.DURATION || '30s';

export const options = {
  scenarios: {
    redirects: {
      executor: 'constant-arrival-rate',
      rate: targetRPS,
      timeUnit: '1s',
      duration,
      preAllocatedVUs: Math.min(targetRPS, 100),
      maxVUs: Math.max(targetRPS * 2, 200),
    },
  },
  thresholds: {
    http_req_duration: ['p(99)<50'],
    http_req_failed: ['rate<0.01'],
    dropped_iterations: ['count==0'],
  },
};

export function setup() {
  const response = http.post(
    `${baseURL}/api/v1/urls`,
    JSON.stringify({
      long_url: 'https://example.com/load-test',
      idempotency_key: `k6-${Date.now()}`,
    }),
    { headers: { 'Content-Type': 'application/json' } },
  );
  check(response, {
    'test URL created': (r) => r.status === 201,
  });
  if (response.status !== 201) {
    throw new Error(`URL creation failed with HTTP ${response.status}: ${response.body}`);
  }
  return { shortCode: response.json('short_code') };
}

export default function ({ shortCode }) {
  const response = http.get(`${baseURL}/${shortCode}`, { redirects: 0 });
  check(response, {
    'redirect returned': (r) => r.status === 302,
    'redirect has Location': (r) => Boolean(r.headers.Location),
  });
}
