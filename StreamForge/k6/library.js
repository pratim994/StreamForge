import http from 'k6/http';
import { check } from 'k6';

export const options = { vus: Number(__ENV.VUS || 10), duration: __ENV.DURATION || '30s', thresholds: { http_req_failed: ['rate<0.01'], http_req_duration: ['p(95)<500', 'p(99)<1000'] } };
export default function () {
  const base = __ENV.BASE_URL || 'http://localhost:8080';
  const token = __ENV.TOKEN;
  const track = __ENV.TRACK_ID;
  if (!token || !track) { throw new Error('TOKEN and TRACK_ID are required'); }
  const headers = { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' };
  const put = http.put(`${base}/v1/me/library/tracks/${track}`, null, { headers });
  check(put, { 'save is successful or idempotent': r => r.status === 200 || r.status === 201 || r.status === 204 });
  const list = http.get(`${base}/v1/me/library?limit=25`, { headers });
  check(list, { 'library list returns 200': r => r.status === 200 });
  if (__ITER % 5 === 0) http.del(`${base}/v1/me/library/tracks/${track}`, null, { headers });
}
