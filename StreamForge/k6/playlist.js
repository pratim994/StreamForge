import http from 'k6/http';
import { check } from 'k6';

export const options = { vus: Number(__ENV.VUS || 5), duration: __ENV.DURATION || '30s', thresholds: { http_req_failed: ['rate<0.02'], http_req_duration: ['p(95)<750', 'p(99)<1500'] } };
export default function () {
  const base = __ENV.BASE_URL || 'http://localhost:8080';
  const token = __ENV.TOKEN;
  const track = __ENV.TRACK_ID;
  if (!token || !track) throw new Error('TOKEN and TRACK_ID are required');
  const headers = { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' };
  const created = http.post(`${base}/v1/me/playlists`, JSON.stringify({ name: `k6-${__VU}-${__ITER}`, description: 'Load-test playlist' }), { headers });
  check(created, { 'playlist created': r => r.status === 201 });
  if (created.status !== 201) return;
  const playlist = created.json();
  const playlistID = playlist.id;
  const etag = created.headers.ETag || `"${playlist.version}"`;
  const add = http.post(`${base}/v1/me/playlists/${playlistID}/tracks`, JSON.stringify({ track_id: track }), { headers: { ...headers, 'If-Match': etag } });
  check(add, { 'track added or duplicate accepted': r => r.status === 200 || r.status === 201 || r.status === 204 });
  http.get(`${base}/v1/me/playlists/${playlistID}`, { headers });
  const updated = add.headers.ETag || etag;
  http.del(`${base}/v1/me/playlists/${playlistID}`, null, { headers: { ...headers, 'If-Match': updated } });
}
