# go-micro-chassis

[![CI](https://github.com/bachhieu/go-micro-chassis/actions/workflows/ci.yml/badge.svg)](https://github.com/bachhieu/go-micro-chassis/actions/workflows/ci.yml)

A modular application runtime and infrastructure toolkit for building
production-ready Go microservices — with a first-class test harness and
security baseline.

> **Status: pre-1.0, Phases 0–5 of the
> [architecture plan](docs/architecture-plan.html) done** (lifecycle,
> runtime modules, transports, infrastructure adapters, observability and
> resilience). Not tagged and not production-proven yet: the API can still
> change. Next: developer tooling (Phase 6) and the release gate (Phase 7).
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

## Planned usage

```go
func main() {
    // read file and env once; each module reads its own section
    config.MustInit(config.WithFile("configs/service.yaml"), config.WithEnv("APP"))
    logger.MustInit()
    defer logger.Close()

    a := app.Instance(
        app.WithName("notification-service"),
        app.WithVersion(version),
        app.WithShutdownTimeout(30*time.Second),
    )
    a.Register(sqlclient.InstallClientManager("sql"))             // infrastructure first
    a.RegisterOptional(redisclient.InstallClientManager("redis"))

    // transport last: starts after the modules, stops before them, runs until SIGINT/SIGTERM
    if err := chassis.New(a, httpserver.New(apiRouter)).Serve(); err != nil {
        os.Exit(1)
    }
}
```

## Documentation

- [Architecture & roadmap](docs/architecture-plan.html)
- [Architecture decision records](docs/adr/)
- [Coding conventions](.agents/context/go-style.md) and [testing](.agents/context/testing.md)
- [Contributing](CONTRIBUTING.md)

## Development

Requires Go 1.26 or newer.

```sh
make check      # build, lint, test, vulnerability scan
make dev-up && make test-integration  # integration tests on PostgreSQL, MySQL, Redis (Docker)
make help       # list all targets
```
