.DEFAULT_GOAL := help

BINARY := bin/outreach-hq

# Local development settings come from .env (copy .env.example to create it).
ifneq (,$(wildcard .env))
include .env
export
endif

# Integration tests use a separate database in the Compose PostgreSQL so they
# never touch development data. CI overrides this with its own service.
# sqlc is pinned here and run through `go run`, so nobody installs it and
# everyone generates identical code. The first run compiles it (about 30 seconds).
SQLC := go run github.com/sqlc-dev/sqlc/cmd/sqlc@v1.31.1

DB_PORT ?= 54320
TEST_DATABASE_URL ?= postgres://outreach:outreach@localhost:$(DB_PORT)/outreach_test?sslmode=disable

.PHONY: help
help: ## List available targets
	@grep -E '^[a-zA-Z_-]+:.*## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*## "} {printf "  %-10s %s\n", $$1, $$2}'

.PHONY: build
build: ## Compile the binary into bin/
	go build -o $(BINARY) ./cmd/outreach-hq

.PHONY: db-up
db-up: ## Start the local PostgreSQL and wait until it accepts connections
	docker compose up --detach --wait db

.PHONY: db-down
db-down: ## Stop the local PostgreSQL (data is kept)
	docker compose down

.PHONY: db-reset
db-reset: ## Delete the local database and all its data, then start a fresh one
	docker compose down --volumes
	$(MAKE) db-up

.PHONY: migrate
migrate: db-up ## Apply pending database migrations to the local database
	@test -f .env || { echo "No .env file. Run: cp .env.example .env"; exit 1; }
	go run ./cmd/outreach-hq migrate

.PHONY: dev
dev: migrate ## Start PostgreSQL, apply migrations, and run the server with settings from .env
	go run ./cmd/outreach-hq serve

.PHONY: test
test: db-up ## Run all Go tests, including database integration tests
	TEST_DATABASE_URL='$(TEST_DATABASE_URL)' go test -race ./...

.PHONY: test-unit
test-unit: ## Run Go tests without a database (integration tests are skipped)
	TEST_DATABASE_URL= go test -race ./...

.PHONY: generate
generate: ## Regenerate Go code from the SQL in db/queries
	$(SQLC) generate

.PHONY: generate-check
generate-check: ## Fail if generated code is out of date with db/queries or db/migrations
	@$(SQLC) diff || { echo "Generated code is stale. Run: make generate"; exit 1; }

.PHONY: lint
lint: ## Check formatting and run go vet
	@unformatted="$$(gofmt -l .)"; \
	if [ -n "$$unformatted" ]; then \
		echo "gofmt needed on:"; echo "$$unformatted"; exit 1; \
	fi
	go vet ./...

.PHONY: check
check: generate-check lint test build ## Everything CI runs
