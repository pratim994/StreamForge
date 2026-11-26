import http from 'k6/http';
import { check } from 'k6';

export const options = {
  vus: Number(__ENV.VUS || 10),
  duration: __ENV.DURATION || '30s',
  thresholds: { http_req_failed: ['rate<0.01'], http_req_duration: ['p(95)<500', 'p(99)<1000'] },
};

export default function () {
  const base = __ENV.BASE_URL || 'http://localhost:8080';
  const res = http.get(`${base}/v1/catalog/tracks?q=paper&limit=25`);
  check(res, { 'catalog search returns 200': (r) => r.status === 200 });
  if (res.status === 200) {
    const payload = res.json();
    if (payload.items?.length) check(http.get(`${base}/v1/catalog/tracks/${payload.items[0].id}`), { 'track detail returns 200': r => r.status === 200 });
    if (payload.next_cursor) check(http.get(`${base}/v1/catalog/tracks?q=paper&limit=25&cursor=${encodeURIComponent(payload.next_cursor)}`), { 'cursor page returns 200': r => r.status === 200 });
  }
}
