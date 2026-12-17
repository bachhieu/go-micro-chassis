# go-micro-chassis

[![CI](https://github.com/bachhieu/go-micro-chassis/actions/workflows/ci.yml/badge.svg)](https://github.com/bachhieu/go-micro-chassis/actions/workflows/ci.yml)

A modular application runtime and infrastructure toolkit for building
production-ready Go microservices — with a first-class test harness and
security baseline.

> **Status: pre-1.0, Phases 0–7 of the
> [architecture plan](docs/architecture-plan.html) done, except the service
> template and the first release.** Not tagged and not production-proven yet:
> the API can still change. [Releasing](docs/guide/releasing.md) lists what
> the first release still needs.
>
> Not related to the [go-micro](https://github.com/micro/go-micro) framework.

## What it does

The chassis standardizes how a Go service is configured, started, observed and
stopped, so each service does not re-solve the same runtime problems:

- Deterministic module lifecycle with dependency ordering, rollback and
  graceful shutdown
- Config, structured logging (`log/slog`), health/readiness/liveness
- HTTP transport and infrastructure adapters (PostgreSQL, MySQL, Redis,
  Redis Streams, MQTT/EMQX, …) as separate Go modules
- OpenTelemetry-based observability and resilience building blocks
- `chassistest`: fake modules, lifecycle assertions and leak detection for
  services built on the chassis

It does **not** contain business logic, force an ORM or broker, or replace
Kubernetes, a service mesh or an API gateway.

## Usage

```go
package main

import (
	"errors"
	"net/http"
	"os"

	chassis "github.com/bachhieu/go-micro-chassis"
	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/database/redb"
	"github.com/bachhieu/go-micro-chassis/database/sqldb"
	"github.com/bachhieu/go-micro-chassis/transport"
	httpserver "github.com/bachhieu/go-micro-chassis/transport/http"
)

func main() {
	// Loads --config, else config.yaml, and sets the logger. Each module
	// reads its own section.
	a := app.Instance(app.WithName("orders"))

	db, dbErr := sqldb.InstallClientManager()
	cache, cacheErr := redb.InstallClientManager()
	// Infrastructure first. Without the cache the service runs degraded.
	if err := errors.Join(dbErr, cacheErr, a.Register(db), a.RegisterOptional(cache)); err != nil {
		os.Exit(1)
	}

	// The API starts last, stops first and runs until SIGINT or SIGTERM.
	api := httpserver.New(http.NewServeMux(), httpserver.WithHealth(a))
	if err := chassis.New(a, transport.New(api)).Serve(); err != nil {
		os.Exit(1)
	}
}
```

The [quick start](docs/guide/quick-start.md) builds a first service step by
step.

## Documentation

- [Guide](docs/guide/README.md): quick start, concepts, recipes, testing,
  operations, security, adoption, releasing
- [Config reference](docs/reference/config.md)
- [Architecture & roadmap](docs/architecture-plan.html)
- [Architecture decision records](docs/adr/)
- [Coding conventions](.agents/context/go-style.md) and [testing](.agents/context/testing.md)
- [Contributing](CONTRIBUTING.md)

## Development

Requires Go 1.26 or newer.

```sh
make check      # build, lint, test, vulnerability scan
make dev-up && make test-integration  # integration tests on PostgreSQL, MySQL, Redis (Docker)
make dev        # run examples/chassis-demo, restart it on change
make help       # list all targets
```
