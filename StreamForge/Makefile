.PHONY: run worker test race vet build migrate-up migrate-down seed sqlc smoke
run:
	go run ./cmd/api
worker:
	go run ./cmd/worker
build:
	go build ./cmd/...
test:
	go test ./...
race:
	go test -race ./...
vet:
	go vet ./...
migrate-up:
	migrate -path migrations -database "$(DATABASE_URL)&x-migrations-table=streamforge_schema_migrations" up
migrate-down:
	migrate -path migrations -database "$(DATABASE_URL)&x-migrations-table=streamforge_schema_migrations" down 1
seed:
	migrate -path migrations -database "$(DATABASE_URL)&x-migrations-table=streamforge_schema_migrations" up
sqlc:
	sqlc generate
smoke:
	bash scripts/smoke_compose.sh
