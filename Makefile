.DEFAULT_GOAL := help

BINARY := bin/outreach-hq

.PHONY: help
help: ## List available targets
	@grep -E '^[a-zA-Z_-]+:.*## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*## "} {printf "  %-10s %s\n", $$1, $$2}'

.PHONY: build
build: ## Compile the binary into bin/
	go build -o $(BINARY) ./cmd/outreach-hq

.PHONY: run
run: ## Run the server in development mode
	APP_ENV=development go run ./cmd/outreach-hq serve

.PHONY: test
test: ## Run all Go tests with the race detector
	go test -race ./...

.PHONY: lint
lint: ## Check formatting and run go vet
	@unformatted="$$(gofmt -l .)"; \
	if [ -n "$$unformatted" ]; then \
		echo "gofmt needed on:"; echo "$$unformatted"; exit 1; \
	fi
	go vet ./...

.PHONY: check
check: lint test build ## Everything CI runs
