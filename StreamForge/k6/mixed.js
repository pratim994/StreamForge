import http from 'k6/http';
import { check } from 'k6';

export const options = { vus: Number(__ENV.VUS || 10), duration: __ENV.DURATION || '1m', thresholds: { http_req_failed: ['rate<0.02'], http_req_duration: ['p(50)<250', 'p(95)<750', 'p(99)<1500'] } };
export default function () {
  const base = __ENV.BASE_URL || 'http://localhost:8080';
  const headers = __ENV.TOKEN ? { Authorization: `Bearer ${__ENV.TOKEN}`, 'Content-Type': 'application/json' } : {};
  const choice = Math.random();
  if (choice < 0.65) {
    const search = http.get(`${base}/v1/catalog/tracks?q=${encodeURIComponent(__ENV.QUERY || 'blue')}&limit=20`);
    check(search, { 'catalog search returns 200': r => r.status === 200 });
    if (search.status === 200 && search.json().items?.length) http.get(`${base}/v1/catalog/tracks/${search.json().items[0].id}`);
  } else if (choice < 0.85 && headers.Authorization && __ENV.TRACK_ID) {
    http.get(`${base}/v1/me/library?limit=20`, { headers });
    http.put(`${base}/v1/me/library/tracks/${__ENV.TRACK_ID}`, null, { headers });
  } else if (headers.Authorization) {
    http.get(`${base}/v1/me/playlists?limit=20`, { headers });
  }
}
