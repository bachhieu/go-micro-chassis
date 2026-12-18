# Tool versions are pinned here and in .github/workflows/ci.yml.
GOLANGCI_LINT_VERSION ?= v2.16.0
GOVULNCHECK_VERSION   ?= v1.11.0
AIR_VERSION           ?= v1.67.7
BENCHSTAT_VERSION     ?= v0.0.0-20261209194708-331cfee220ce
APIDIFF_VERSION       ?= v0.0.0-20261216152054-b7a3c825e62f
CYCLONEDX_VERSION     ?= v1.12.0
GO_LICENSES_VERSION   ?= v2.0.1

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
export CHASSIS_TEST_REDIS_CONTAINER ?= chassis-dev-redis-1
export CHASSIS_TEST_MQTT_URL      ?= mqtt://127.0.0.1:11883
export CHASSIS_TEST_MQTT_CONTAINER ?= chassis-dev-emqx-1
export CHASSIS_TEST_S3_ENDPOINT   ?= http://127.0.0.1:19000
export CHASSIS_TEST_S3_ACCESS_KEY ?= chassis
export CHASSIS_TEST_S3_SECRET_KEY ?= chassis-secret
export CHASSIS_TEST_KAFKA_BROKERS ?= 127.0.0.1:19092
export CHASSIS_TEST_KAFKA_CONTAINER ?= chassis-dev-kafka-1
export CHASSIS_TEST_NATS_URL      ?= nats://127.0.0.1:14222
export CHASSIS_TEST_NATS_CONTAINER ?= chassis-dev-nats-1
export CHASSIS_TEST_RABBITMQ_URL  ?= amqp://127.0.0.1:15673
export CHASSIS_TEST_RABBITMQ_PASSWORD ?= chassis
export CHASSIS_TEST_RABBITMQ_CONTAINER ?= chassis-dev-rabbitmq-1

.PHONY: test-integration
test-integration: ## Run integration tests of every module (needs make dev-up)
	@$(call each,go test -tags integration -count=1 ./...)

.PHONY: dev-up
dev-up: ## Start the databases, brokers, MinIO and Jaeger of compose.yaml and wait until healthy
	docker compose up -d --wait

.PHONY: dev-down
dev-down: ## Stop the compose.yaml containers and delete their data
	docker compose down -v

.PHONY: dev-logs
dev-logs: ## Follow the logs of the compose.yaml containers
	docker compose logs -f --tail=50

.PHONY: dev-seed
dev-seed: ## Create the tables of examples/chassis-demo and add sample orders (needs make dev-up)
	go run ./examples/chassis-demo migrate up
	docker compose exec -T postgres psql -v ON_ERROR_STOP=1 -U chassis -d orders < examples/chassis-demo/seed.sql

.PHONY: dev
dev: ## Run examples/chassis-demo and restart it when a file changes (needs make dev-seed); loads .env
	@set -a; if [ -f .env ]; then . ./.env; fi; set +a; \
		go run github.com/air-verse/air@$(AIR_VERSION) -c .air.toml

.PHONY: cover
cover: ## Run tests with coverage report
	go test -coverpkg=./... -coverprofile=coverage.out ./...
	go tool cover -func=coverage.out

.PHONY: bench
bench: ## Run the benchmarks; BENCH_COUNT=10 for numbers to compare
	@go test -run='^$$' -bench=. -benchmem -count=$(BENCH_COUNT) $(BENCH_FLAGS) $(BENCH_PACKAGES)

BENCH_COUNT    ?= 1
BENCH_PACKAGES  = ./app/internal/lifecycle ./transport/http

.PHONY: bench-compare
bench-compare: ## Compare two outputs of make bench: OLD=old.txt NEW=new.txt
	go run golang.org/x/perf/cmd/benchstat@$(BENCHSTAT_VERSION) $(OLD) $(NEW)

.PHONY: soak
soak: ## Keep an HTTP server under load, then stop it: SOAK=5m
	CHASSIS_SOAK_DURATION=$(SOAK) go test -race -count=1 -timeout=0 -v -run=TestShutdownUnderLoad ./transport/http/test

SOAK ?= 1m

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

# Packages whose config docs/reference/config.md describes.
CONFIG_PACKAGES = ./app/... ./crypto ./auth/oidc ./auth/login ./storage/s3 ./logger/... ./logger/fluentd ./idempotency ./admin ./worker ./scheduler ./transport/... ./transport/grpc ./client/http ./client/grpc \
	./database/sqldb ./database/redb ./brokers ./brokers/kafka ./brokers/mqtt ./brokers/nats ./brokers/inbox ./brokers/outbox ./brokers/rabbitmq ./brokers/redisstream \
	./noti/... ./noti/firebase ./resilience/retry ./observability

.PHONY: docs
docs: ## Write docs/reference/config.md from the Config structs
	go run ./cmd/chassis config docs $(CONFIG_PACKAGES) > docs/reference/config.md

.PHONY: docs-diff
docs-diff: ## Fail if docs/reference/config.md is not up to date
	@go run ./cmd/chassis config docs $(CONFIG_PACKAGES) | diff --strip-trailing-cr -u docs/reference/config.md - \
		|| { echo "run make docs"; exit 1; }

.PHONY: api-diff
api-diff: ## Show the exported API changes since BASE (a tag; default origin/main)
	@APIDIFF_VERSION=$(APIDIFF_VERSION) sh scripts/api-diff.sh $(BASE)

BASE ?= origin/main

# The examples are not released.
RELEASED_MODULES = $(foreach m,$(MODULES),$(if $(findstring /examples/,$(m)),,$(m)))

.PHONY: sbom
sbom: ## Write the SBOM of every released module to dist/ (CycloneDX)
	@mkdir -p dist
	@root="$$(pwd)"; for m in $(RELEASED_MODULES); do \
		name=$$(cd "$$m" && awk '$$1 == "module" { print $$2 }' go.mod | sed 's|.*/go-micro-chassis||; s|^/||; s|/|-|g'); \
		(cd "$$m" && GOWORK=off go run github.com/CycloneDX/cyclonedx-gomod/cmd/cyclonedx-gomod@$(CYCLONEDX_VERSION) \
			mod -licenses -json -output "$$root/dist/sbom-$${name:-core}.json") || exit 1; \
	done

.PHONY: licenses
licenses: ## Fail if a dependency has a license that restricts its users
	@$(call each,go run github.com/google/go-licenses/v2@$(GO_LICENSES_VERSION) check --disallowed_types=forbidden$(,)restricted$(,)unknown --ignore github.com/bachhieu/go-micro-chassis ./...)

, := ,

.PHONY: release-check
release-check: ## Check that TAG (vX.Y.Z or database/sqldb/vX.Y.Z) can be released
	@sh scripts/release-check.sh $(TAG)

.PHONY: check
check: build lint test examples vuln ## Run everything CI runs (except race)
