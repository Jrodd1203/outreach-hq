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
OAPI_CODEGEN := go run github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.9.0
GOLANGCI_LINT := go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0
GITLEAKS := go run github.com/zricethezav/gitleaks/v8@v8.30.1
APIGEN := internal/httpapi/apigen/api.gen.go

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

.PHONY: bootstrap
bootstrap: migrate ## Create the local organization: make bootstrap ORG="Name" ADMIN_EMAIL=you@example.org
	go run ./cmd/outreach-hq bootstrap -org "$(ORG)" -admin-email "$(ADMIN_EMAIL)"

.PHONY: dev
dev: migrate ## Start PostgreSQL, apply migrations, and run the server with settings from .env
	go run ./cmd/outreach-hq serve

.PHONY: docker-build
docker-build: ## Build the container image as outreach-hq:dev
	docker build --tag outreach-hq:dev .

.PHONY: docker-up
docker-up: ## Build the image and run it with the local PostgreSQL, in development mode
	docker compose --profile app up --build --detach --wait

.PHONY: docker-down
docker-down: ## Stop the application container and the local PostgreSQL (data is kept)
	docker compose --profile app down

.PHONY: test
test: db-up ## Run all Go tests, including database integration tests
	TEST_DATABASE_URL='$(TEST_DATABASE_URL)' go test -race ./...

.PHONY: test-unit
test-unit: ## Run Go tests without a database (integration tests are skipped)
	TEST_DATABASE_URL= go test -race ./...

.PHONY: generate
generate: ## Regenerate Go code from db/queries (sqlc) and api/openapi.yaml (oapi-codegen)
	$(SQLC) generate
	$(OAPI_CODEGEN) -config api/oapi-codegen.yaml -o $(APIGEN) api/openapi.yaml

.PHONY: generate-check
generate-check: ## Fail if generated code is out of date with its SQL or OpenAPI source
	@$(SQLC) diff || { echo "Generated database code is stale. Run: make generate"; exit 1; }
	@tmp="$$(mktemp)"; trap 'rm -f "$$tmp"' EXIT; \
	$(OAPI_CODEGEN) -config api/oapi-codegen.yaml -o "$$tmp" api/openapi.yaml && \
	cmp -s "$$tmp" $(APIGEN) || { echo "Generated API code is stale. Run: make generate"; exit 1; }

.PHONY: test-ci
test-ci: ## Run all Go tests against the database in TEST_DATABASE_URL, which must be set
	@test -n "$$TEST_DATABASE_URL" || { echo "TEST_DATABASE_URL is not set; integration tests would be skipped"; exit 1; }
	go test -race ./...

.PHONY: lint
lint: ## Run golangci-lint (formatting, vet, and the linters in .golangci.yml)
	$(GOLANGCI_LINT) run ./...

.PHONY: secrets
secrets: ## Scan the whole git history for committed secrets
	$(GITLEAKS) git --redact --no-banner .

.PHONY: check
check: generate-check lint test build ## What CI runs, against the local database
