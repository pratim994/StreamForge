# StreamForge

StreamForge is a Go backend for a fictional media catalog and user library. It provides catalog search, user registration and token sessions, saved tracks, playlists, subscription access decisions, and durable domain events. Catalog records and users are synthetic. It does not stream audio or charge payments.

## Architecture

```mermaid
flowchart LR
  Client --> API[Chi REST API]
  API --> Auth[Auth]
  API --> Catalog[Catalog]
  API --> Library[Library and playlists]
  API --> Entitlement[Entitlements]
  Auth --> PG[(PostgreSQL source of truth)]
  Catalog --> PG
  Library --> PG
  Entitlement --> PG
  Catalog -. cache aside .-> Redis[(Optional Redis)]
  Auth --> Outbox[(Transactional outbox)]
  Library --> Outbox
  Outbox --> Worker[Outbox worker]
  Worker --> Kafka[Optional Kafka or Redpanda]
  Worker -. when Kafka is absent .-> History[(PostgreSQL event history)]
  API --> Telemetry[Prometheus and OpenTelemetry]
  Worker --> Telemetry
```

This is a modular monolith: domains have separate internal packages and share one deployable API/worker codebase. It keeps transactions local and avoids service-to-service failure modes before independent scaling or ownership boundaries justify them. PostgreSQL is the source of truth because user state, playlist ordering, audit rows, and event creation need relational constraints and transactions. Redis is an optional cache-aside layer; read failures fall back to PostgreSQL. The outbox commits events with the business write, so a process crash cannot leave a successful write without its event. Worker delivery is at least once; consumers should deduplicate by event ID. The modules can later become services by assigning table ownership and publishing versioned event/API contracts, if measured operational needs support that cost.

## Implemented components

- Go 1.26, Chi, pgx, PostgreSQL 17, SQL migrations, and sqlc generated catalog queries (`internal/database/dbgen`). The catalog repository is on sqlc; auth, library, entitlement, and worker queries remain parameterized pgx SQL and can be migrated incrementally.
- Argon2id passwords, signed access JWTs, hashed rotating refresh tokens, replay revocation, and user identity derived from validated token claims.
- Catalog search uses PostgreSQL full-text search with title fallback and stable keyset ordering `(title, id)`. Search cursors are opaque base64url tokens.
- Library saves are idempotent. Playlist mutations use ownership filters, transactions, ordered tracks, and required `If-Match` versions; stale writes return `409`.
- A PostgreSQL transactional outbox uses `FOR UPDATE SKIP LOCKED`, bounded batches, capped exponential retry, poison-event status, and event IDs as Kafka keys. Without Kafka, the worker writes idempotent receipts to `event_history`.
- Redis cache-aside stores catalog details and search pages with TTLs and singleflight request coalescing. Redis is optional and bounded by connection/pool timeouts.
- Prometheus text metrics are available at API `/metrics` and worker `:9090/metrics`. They include HTTP counts/errors/durations, pgx query duration/errors, pool stats, cache hits/misses/errors, outbox pending count, and worker delivery/failure/duration measurements.
- OpenTelemetry traces cover HTTP, pgx, Redis, catalog repository operations, and worker batches/events. Traces export by OTLP/HTTP when `OTEL_EXPORTER_OTLP_ENDPOINT` is configured; otherwise the SDK uses a no-export provider.
- `/docs` serves Swagger UI (the UI assets load from unpkg) and `/openapi.yaml` serves the embedded OpenAPI 3.1 document. CORS is configured by `CORS_ALLOWED_ORIGINS`.

## Database model

The migrations define `users`, `refresh_tokens`, `artists`, `albums`, `tracks`, `subscriptions`, `playlists`, `playlist_tracks`, `user_library`, `outbox_events`, `audit_log`, and `event_history`. UUID keys, foreign keys, unique and check constraints, generated full-text vectors, and indexes support common lookups. Migration `000002_seed` uses stable identifiers and conflict-safe inserts. `golang-migrate` applies and rolls back versioned SQL; run migrations once before starting API and worker processes.

## Local setup

Requirements: Go 1.26 (or the version declared in `go.mod`), Docker Compose, and optionally `migrate`, `sqlc`, and k6.

```sh
cp .env.example .env
docker compose up --build
```

Compose starts PostgreSQL, Redis, Redpanda, migrations/seed data, API, and worker. Persistent PostgreSQL and Redpanda volumes are used. The API is at `http://localhost:8080`; worker metrics are at `http://localhost:9090/metrics`. Local compose secrets are development-only. To run processes outside Compose, set `DATABASE_URL`, apply migrations, then run `go run ./cmd/api` and `go run ./cmd/worker` in separate shells. Kafka can be omitted; the worker then records events in PostgreSQL history.

Useful commands:

```sh
make test                 # go test ./...
make race                 # go test -race ./...
make vet                  # go vet ./...
make build                # go build ./cmd/...
make sqlc                 # regenerate typed catalog database code
make migrate-up           # apply migrations
make migrate-down         # roll back one migration
make smoke                # Docker Compose dependency and failure smoke checks
```

`make migrate-up/down` use `DATABASE_URL`. The Compose migration service uses its internal database address. `scripts/smoke_auth.py` exercises registration, login, refresh rotation/replay, library, playlist ownership and conflicting concurrent updates, and entitlements against a running local API.

## Configuration

| Variable | Purpose |
| --- | --- |
| `DATABASE_URL` | PostgreSQL connection URL. For Neon use a TLS URL (`sslmode=require`) and the pooled endpoint for application traffic. |
| `HTTP_ADDR`, `PORT` | API listen address; `PORT` takes precedence when numeric. |
| `HTTP_READ_TIMEOUT`, `HTTP_WRITE_TIMEOUT` | Optional HTTP timeouts. Header and idle timeouts are set internally. |
| `REDIS_URL` | Optional Redis URL. For Upstash use its TLS `rediss://` URL and token/password. |
| `CORS_ALLOWED_ORIGINS` | Comma-separated exact origins; `*` allows public non-credentialed requests. |
| `AUTH_SIGNING_KEY` | At least 32 random bytes. Never use the Compose fallback outside local development. |
| `JWT_ISSUER`, `JWT_AUDIENCE` | Access token claims; default to `streamforge` and `streamforge-api`. |
| `OUTBOX_ADMIN_TOKEN` | Separate bearer secret for read-only `/v1/admin/outbox`. |
| `SUBSCRIPTION_ADMIN_TOKEN` | Separate secret for synthetic subscription updates; it does not indicate a payment. |
| `KAFKA_BROKERS`, `KAFKA_TOPIC` | Worker Kafka-compatible broker list and topic. Empty brokers select PostgreSQL event history. |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | Optional OTLP/HTTP collector endpoint. Leave unset for no export. |
| `WORKER_METRICS_ADDR` | Worker Prometheus listener; defaults to `:9090`. |

Never commit real secret values. Redis failures are logged without exposing credentials and do not disable catalog reads.

## API and demo flow

OpenAPI is in [`openapi.yaml`](openapi.yaml), with an explorer at `/docs`. There is no hosted public demo URL configured. Seed catalog IDs are stable for local exploration.

```sh
BASE=http://localhost:8080
curl "$BASE/v1/catalog/tracks?q=northern&limit=10"
curl "$BASE/v1/catalog/tracks/30000000-0000-4000-8000-000000000001"
curl "$BASE/healthz"
curl "$BASE/readyz"
curl "$BASE/metrics"

# Register a fresh synthetic user. Keep the returned token private.
curl -sS -X POST "$BASE/v1/auth/register" -H 'Content-Type: application/json' \
  -d '{"email":"listener@example.test","password":"correct horse battery staple"}'
```

Use the response `access_token` as `Authorization: Bearer ...` for `/v1/me/library`, `/v1/me/playlists`, and `/v1/me/tracks/{id}/access`. Save a seeded track with `PUT /v1/me/library/tracks/30000000-0000-4000-8000-000000000001`. Create a playlist with `POST /v1/me/playlists`; use its `ETag` as `If-Match` for mutations, and refresh it from each successful response. Inspect event state with `Authorization: Bearer $OUTBOX_ADMIN_TOKEN` at `/v1/admin/outbox`.

Catalog search accepts `q`, `artist_id`, `album_id`, `genre`, and `limit` (1–100). The first response includes `next_cursor`; pass it as `cursor` for the next page. Empty searches return an empty `items` array and `next_cursor: ""`.

## Tests and load scripts

The unit suite includes auth token validation, cache fallback/key behavior, entitlement decisions, event retry behavior, HTTP validation, CORS, and cursor encoding. `scripts/smoke_auth.py` runs HTTP integration and concurrency flows. `internal/events/postgres_integration_test.go` tests concurrent worker claims and duplicate local delivery when `TEST_DATABASE_URL` points to a migrated disposable database; it skips when the variable is unset. `scripts/smoke_compose.sh` starts the full stack and checks auth, Redis fallback, PostgreSQL readiness recovery, and outbox concurrency/idempotency.

```sh
go test ./...
go test -race ./...
go vet ./...
go build ./cmd/...
make smoke
```

The k6 workloads use configurable `VUS` and `DURATION`; authenticated workloads also require `TOKEN` and `TRACK_ID`:

```sh
BASE_URL=http://localhost:8080 VUS=25 DURATION=1m k6 run k6/catalog.js
BASE_URL=http://localhost:8080 TOKEN="$ACCESS_TOKEN" TRACK_ID=30000000-0000-4000-8000-000000000001 k6 run k6/library.js
BASE_URL=http://localhost:8080 TOKEN="$ACCESS_TOKEN" TRACK_ID=30000000-0000-4000-8000-000000000001 k6 run k6/playlist.js
BASE_URL=http://localhost:8080 TOKEN="$ACCESS_TOKEN" TRACK_ID=30000000-0000-4000-8000-000000000001 k6 run k6/mixed.js
```

Scripts set p50/p95/p99 latency and error-rate thresholds; results depend on the environment. No benchmark measurements are claimed here.

### Validation run

The implementation run completed `go test ./...`, `go test -race ./...`, `go vet ./...`, and `go build ./cmd/...` successfully. The Compose smoke script also completed, including its PostgreSQL-backed concurrent outbox/idempotency test. It observed a consumable Redpanda event, a populated Redis catalog key followed by successful catalog reads with Redis stopped, and `/readyz` returning unavailable while PostgreSQL was stopped and ready again after restart. Render and Compose YAML parsed successfully. No Neon or Upstash credentials were available, so live cloud connectivity, account limits, and deployed URL behavior have not been tested.

## Render, Neon, and Upstash deployment

`render.yaml` defines Docker-based API and worker services with `/healthz` for the API. Create a Neon PostgreSQL database and configure `DATABASE_URL` with its TLS pooled connection string. Set separate random secrets for `AUTH_SIGNING_KEY`, `OUTBOX_ADMIN_TOKEN`, and `SUBSCRIPTION_ADMIN_TOKEN`. Configure `REDIS_URL` using the Upstash TLS URL/token, and set an exact frontend origin in `CORS_ALLOWED_ORIGINS` if a browser client is used. Kafka is optional; omit `KAFKA_BROKERS` to keep durable event history in PostgreSQL. No deployment URL or cloud account integration is included in this repository.

Apply migrations against Neon before serving new code:

```sh
migrate -path migrations -database "$DATABASE_URL" up
```

Run this as a controlled release step from a trusted machine or deployment job. Do not point migrations at Render's ephemeral/free database. The API's database readiness check is bounded; sleeping API instances and Neon scale-to-zero can still add cold-start latency. Upstash availability and quotas are external constraints. The checked-in Render blueprint has no secret values; populate them in Render's environment settings. Validate the exact connection strings and secret availability in the deployment dashboard before release.

## Reliability and security boundaries

Writes to library/playlists/auth include their outbox rows in the same PostgreSQL transaction. Worker claims use `SKIP LOCKED`, batches are bounded, failed sends retry with capped exponential delay, and attempts eventually move poison events to `failed`. Kafka publishing is synchronous with bounded write timeouts; duplicate delivery remains possible. PostgreSQL event history uses the outbox ID as a unique receipt key. Redis is an optimization only. `/healthz` reports process liveness; `/readyz` checks PostgreSQL. Request bodies and HTTP timeouts are bounded, SQL uses parameters, ownership comes from token claims, and error responses avoid internal details. JWT signing and admin secrets must be supplied securely.

## Limitations

- Only catalog repository SQL is generated by sqlc so far; remaining repositories use parameterized pgx statements.
- OpenTelemetry export requires an external collector endpoint. Swagger UI assets are loaded from a CDN, although the OpenAPI document is embedded locally.
- PostgreSQL integration tests require a migrated database and are skipped without `TEST_DATABASE_URL`; Compose smoke runs them explicitly. There is no Testcontainers dependency.
- A single-process hosted worker mode is not implemented; Render configuration uses the separate worker service.
- Kafka is at-least-once. Downstream consumers must deduplicate by event ID.
- CORS supports configured origins, methods, and headers; credentials are not enabled.
- k6 scripts are workloads only; no throughput or latency results have been measured or published.
- No payment provider, real media files, public demo account, or hosted demo URL exists.
