# Tool versions are pinned here and in .github/workflows/ci.yml.
GOLANGCI_LINT_VERSION ?= v2.16.0
GOVULNCHECK_VERSION   ?= v1.11.0

GOLANGCI_LINT = go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)
GOVULNCHECK   = go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION)

# Every module of the workspace (go.work): the core and each adapter.
MODULES := $(subst \,/,$(shell go list -m -f '{{.Dir}}'))
# each runs a command in every module directory and stops at the first failure.
each = for m in $(MODULES); do (cd "$$m" && $(1)) || exit 1; done

.DEFAULT_GOAL := check

.PHONY: help
help: ## Show available targets
	@grep -E '^[a-zA-Z_-]+:.*## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*## "}; {printf "  %-12s %s\n", $$1, $$2}'

.PHONY: build
build: ## Compile all packages of every module
	@$(call each,go build ./...)

.PHONY: test
test: ## Run unit tests of every module
	@$(call each,go test ./...)

.PHONY: test-race
test-race: ## Run unit tests with the race detector (needs CGO)
	@$(call each,go test -race ./...)

# Integration tests run against the containers of compose.yaml (make dev-up).
# Override these to test against other servers.
export CHASSIS_TEST_POSTGRES_DSN ?= postgres://chassis:chassis@127.0.0.1:15432/chassis?sslmode=disable
export CHASSIS_TEST_MYSQL_DSN    ?= chassis:chassis@tcp(127.0.0.1:13306)/chassis?parseTime=true
export CHASSIS_TEST_REDIS_ADDR   ?= 127.0.0.1:16379
export CHASSIS_TEST_OTLP_ENDPOINT ?= http://127.0.0.1:14317
export CHASSIS_TEST_JAEGER_URL    ?= http://127.0.0.1:16686
export CHASSIS_TEST_REDIS_PASSWORD ?= chassis
export CHASSIS_TEST_MQTT_URL      ?= mqtt://127.0.0.1:11883

.PHONY: test-integration
test-integration: ## Run integration tests of every module (needs make dev-up)
	@$(call each,go test -tags integration -count=1 ./...)

.PHONY: dev-up
dev-up: ## Start PostgreSQL, MySQL, Redis, Jaeger and EMQX (compose.yaml) and wait until healthy
	docker compose up -d --wait

.PHONY: dev-down
dev-down: ## Stop the compose.yaml containers and delete their data
	docker compose down -v

.PHONY: cover
cover: ## Run tests with coverage report
	go test -coverpkg=./... -coverprofile=coverage.out ./...
	go tool cover -func=coverage.out

.PHONY: bench
bench: ## Run benchmarks
	go test -run=^$$ -bench=. -benchmem ./...

.PHONY: fmt
fmt: ## Format code
	$(GOLANGCI_LINT) fmt

.PHONY: lint
lint: ## Run golangci-lint in every module
	@$(call each,$(GOLANGCI_LINT) run)

.PHONY: vuln
vuln: ## Scan every module for known vulnerabilities
	@$(call each,$(GOVULNCHECK) ./...)

.PHONY: vet
vet: ## Run go vet in every module
	@$(call each,go vet ./...)

.PHONY: tidy-diff
tidy-diff: ## Fail if a go.mod or go.sum is not tidy
	@$(call each,go mod tidy -diff)

.PHONY: tidy
tidy: ## Tidy go.mod and go.sum of every module
	@$(call each,go mod tidy)

.PHONY: examples
examples: ## Run every examples program from the repo root (CHASSIS_EXAMPLE_SMOKE=1)
	@for pkg in $$(go list $(addsuffix /...,$(MODULES)) | grep -E '/examples(/|$$)'); do \
		echo "### go run $$pkg"; \
		CHASSIS_EXAMPLE_SMOKE=1 go run $$pkg || exit 1; \
	done

.PHONY: check
check: build lint test examples vuln ## Run everything CI runs (except race)
