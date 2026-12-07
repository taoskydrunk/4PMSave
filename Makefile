.PHONY: db-up db-down run test import-sqlite

DB_URL ?= postgres://fourpm:fourpm@127.0.0.1:5432/fourpm?sslmode=disable

db-up:
	docker compose up -d --wait

db-down:
	docker compose down

run: db-up
	go run ./cmd/4pmsave

# tests create and drop their own schema in the local database
test: db-up
	TEST_DATABASE_URL="$(DB_URL)" go test ./...

# copy data from the SQLite database used by v0.0.2 (~/.4pmsave/4pmsave.db)
import-sqlite: db-up
	go run ./cmd/4pmsave import-sqlite
