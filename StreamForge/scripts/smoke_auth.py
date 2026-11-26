#!/usr/bin/env python3
"""Exercise registration, login, refresh rotation, and replay revocation."""
import json
import base64
import os
import secrets
from concurrent.futures import ThreadPoolExecutor
import urllib.error
import urllib.request


BASE = os.environ.get("BASE_URL", "http://localhost:8080").rstrip("/")


def request(path, payload=None, token=None, method="POST", if_match=None):
    data = json.dumps(payload).encode() if payload is not None else None
    headers = {"Content-Type": "application/json"} if data is not None else {}
    if token:
        headers["Authorization"] = f"Bearer {token}"
    if if_match:
        headers["If-Match"] = if_match
    req = urllib.request.Request(
        BASE + path, data=data, headers=headers, method=method
    )
    try:
        with urllib.request.urlopen(req, timeout=5) as response:
            body = response.read()
            return response.status, json.loads(body) if body else {}, response.headers
    except urllib.error.HTTPError as error:
        body = error.read()
        return error.code, json.loads(body) if body else {}, error.headers


email = f"smoke-{secrets.token_hex(6)}@example.test"
password = "correct horse battery staple"
status, tokens, _ = request("/v1/auth/register", {"email": email, "password": password})
assert status == 201, f"registration returned {status}"
user_id = json.loads(base64.urlsafe_b64decode(tokens["access_token"].split(".")[1] + "==")).get("sub")
status, login, _ = request("/v1/auth/login", {"email": email, "password": password})
assert status == 200 and login.get("refresh_token"), f"login returned {status}"
track_id = "30000000-0000-4000-8000-000000000001"
premium_track = "30000000-0000-4000-8000-000000000002"
status, _, _ = request("/v1/me/library", method="GET")
assert status == 401, f"unauthorized library read returned {status}"
status, _, _ = request(f"/v1/me/library/tracks/{track_id}", token=login["access_token"], method="PUT")
assert status == 204, f"library add returned {status}"
with ThreadPoolExecutor(max_workers=2) as pool:
    duplicate_saves = list(pool.map(lambda _: request(
        f"/v1/me/library/tracks/{track_id}", token=login["access_token"], method="PUT",
    )[0], range(2)))
assert duplicate_saves == [204, 204], f"duplicate saves returned {duplicate_saves}"
status, page, _ = request("/v1/me/library", token=login["access_token"], method="GET")
assert status == 200 and any(item["id"] == track_id for item in page["items"]), "saved track not listed"
status, _, _ = request("/v1/me/library/tracks/not-a-uuid", token=login["access_token"], method="PUT")
assert status == 400, f"invalid track ID returned {status}"
status, _, _ = request(f"/v1/me/library/tracks/{track_id}", token=login["access_token"], method="DELETE")
assert status == 204, f"library remove returned {status}"
status, created, headers = request("/v1/me/playlists", {"name": "Smoke Set", "description": "integration check"}, token=login["access_token"])
assert status == 201, f"playlist create returned {status}"
playlist_id = created["id"]
etag = headers["ETag"]
with ThreadPoolExecutor(max_workers=2) as pool:
    concurrent = list(pool.map(lambda description: request(
        f"/v1/me/playlists/{playlist_id}", {"description": description},
        token=login["access_token"], method="PATCH", if_match=etag,
    ), ["concurrent-a", "concurrent-b"]))
statuses = sorted(result[0] for result in concurrent)
assert statuses == [200, 409], f"concurrent playlist writes returned {statuses}"
etag = next(result[2]["ETag"] for result in concurrent if result[0] == 200)
status, _, headers = request(f"/v1/me/playlists/{playlist_id}/tracks", {"track_id": track_id}, token=login["access_token"], if_match=etag)
assert status == 204, f"playlist track add returned {status}"
etag = headers["ETag"]
status, detail, _ = request(f"/v1/me/playlists/{playlist_id}", token=login["access_token"], method="GET")
assert status == 200 and len(detail["tracks"]) == 1, "playlist detail missing ordered track"
status, _, _ = request(f"/v1/me/playlists/{playlist_id}", {"description": "updated"}, token=login["access_token"], method="PATCH", if_match='"1"')
assert status == 409, f"stale playlist version returned {status}"
status, _, headers = request(f"/v1/me/playlists/{playlist_id}", {"description": "updated"}, token=login["access_token"], method="PATCH", if_match=etag)
assert status == 200, f"playlist update returned {status}"
etag = headers["ETag"]
status, other, _ = request("/v1/auth/register", {"email": f"other-{secrets.token_hex(5)}@example.test", "password": password})
assert status == 201, f"second account registration returned {status}"
status, _, _ = request(f"/v1/me/playlists/{playlist_id}", token=other["access_token"], method="GET")
assert status == 404, f"cross-user playlist read returned {status}"
status, _, _ = request(f"/v1/me/playlists/{playlist_id}", token=login["access_token"], method="DELETE", if_match=etag)
assert status == 204, f"playlist delete returned {status}"
status, access, _ = request(f"/v1/me/tracks/{premium_track}/access", token=login["access_token"], method="GET")
assert status == 200 and not access["allowed"], "free user accessed a premium track"
status, _, _ = request(
    f"/v1/admin/users/{user_id}/subscription",
    {"tier": "premium", "status": "active"},
    token="local-compose-only-subscription-admin-token-change-this",
    method="PUT",
)
assert status == 200, f"subscription admin update returned {status}"
status, access, _ = request(f"/v1/me/tracks/{premium_track}/access", token=login["access_token"], method="GET")
assert status == 200 and access["allowed"], "active premium user could not access premium track"
old_refresh = login["refresh_token"]
status, rotated, _ = request("/v1/auth/refresh", {"refresh_token": old_refresh})
assert status == 200 and rotated.get("refresh_token") != old_refresh, f"rotation returned {status}"
status, _, _ = request("/v1/auth/refresh", {"refresh_token": old_refresh})
assert status == 401, f"replay returned {status}, expected 401"
status, _, _ = request("/v1/auth/refresh", {"refresh_token": rotated["refresh_token"]})
assert status == 401, f"replay did not revoke active sessions (got {status})"
print("auth, refresh replay, library, playlist ownership/conflicts, and entitlement flows passed")
