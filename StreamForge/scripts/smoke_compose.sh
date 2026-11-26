#!/usr/bin/env bash
set -euo pipefail

compose=(docker compose)
api_port=${API_PORT:-8080}
db_port=${POSTGRES_PORT:-5432}
worker_metrics_port=${WORKER_METRICS_PORT:-9090}
go_bin=${GO_BIN:-go}
export BASE_URL="http://127.0.0.1:${api_port}"
export NO_PROXY="${NO_PROXY:+$NO_PROXY,}127.0.0.1,localhost"
export no_proxy="$NO_PROXY"
cleanup() { "${compose[@]}" down; }
trap cleanup EXIT

"${compose[@]}" up --build -d
for _ in $(seq 1 60); do
  if curl -fsS "$BASE_URL/readyz" >/dev/null; then break; fi
  sleep 2
done
curl -fsS "$BASE_URL/healthz" >/dev/null
curl -fsS "http://localhost:${worker_metrics_port}/metrics" | rg -q 'outbox_worker_processing_seconds'
curl -fsS "$BASE_URL/metrics" | rg -q 'database_operation_duration_seconds_count'
curl -fsS "$BASE_URL/docs" | rg -q 'SwaggerUIBundle'
curl -fsS "$BASE_URL/openapi.yaml" | rg -q 'openapi: 3.1.0'
python3 scripts/smoke_auth.py

# Confirm the separate worker delivered an event to the Kafka-compatible broker.
for _ in $(seq 1 30); do
  if docker compose exec -T postgres psql -U streamforge -d streamforge -tAc \
    "SELECT count(*) FROM outbox_events WHERE status='delivered'" | rg -q '[1-9]'; then break; fi
  sleep 1
done
kafka_message=$(docker compose exec -T redpanda rpk topic consume streamforge.events -n 1 -f '%v\n')
printf '%s\n' "$kafka_message" | rg -q '"type":"(UserRegistered|TrackAddedToLibrary|PlaylistCreated|PlaylistUpdated|PlaylistTrackAdded|PlaylistTrackRemoved)"'

# Warm a catalog detail cache entry, then verify Redis failure falls through to PostgreSQL.
curl -fsS "$BASE_URL/v1/catalog/tracks/30000000-0000-4000-8000-000000000001" >/dev/null
docker compose exec -T redis redis-cli --scan --pattern 'streamforge:v1:catalog:track:*' | rg -q .
docker compose stop redis
curl -fsS "$BASE_URL/v1/catalog/tracks/30000000-0000-4000-8000-000000000001" >/dev/null
docker compose start redis

# Check bounded readiness failure and recovery after PostgreSQL restarts.
docker compose stop postgres
sleep 2
if curl -fsS "$BASE_URL/readyz" >/dev/null; then
  echo "readiness unexpectedly succeeded with PostgreSQL stopped" >&2
  exit 1
fi
docker compose start postgres
for _ in $(seq 1 60); do
  if curl -fsS "$BASE_URL/readyz" >/dev/null; then break; fi
  sleep 2
done
curl -fsS "$BASE_URL/readyz" >/dev/null

# Run the migrated PostgreSQL outbox concurrency/idempotency integration test.
docker compose stop worker
TEST_DATABASE_URL="postgres://streamforge:local_dev_only@localhost:${db_port}/streamforge?sslmode=disable" \
  GOCACHE="${GOCACHE:-/tmp/streamforge-gocache}" \
  "$go_bin" test ./internal/events -run TestConcurrentWorkersAndDuplicateLocalDelivery -count=1

echo "Compose smoke checks passed (HTTP, auth, Redis fallback, PostgreSQL recovery, outbox concurrency)."
