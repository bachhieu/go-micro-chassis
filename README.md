# go-micro-chassis

[![CI](https://github.com/bachhieu/go-micro-chassis/actions/workflows/ci.yml/badge.svg)](https://github.com/bachhieu/go-micro-chassis/actions/workflows/ci.yml)

A modular application runtime and infrastructure toolkit for building
production-ready Go microservices — with a first-class test harness and
security baseline.

> **Status: Phase 0 (foundation).** Nothing here is ready for production use.
> The API is a draft and will change.
>
> Not related to the [go-micro](https://github.com/micro/go-micro) framework.

## What it does

The chassis standardizes how a Go service is configured, started, observed and
stopped, so each service does not re-solve the same runtime problems:

- Deterministic module lifecycle with dependency ordering, rollback and
  graceful shutdown
- Config, structured logging (`log/slog`), health/readiness/liveness
- HTTP transport and infrastructure adapters (PostgreSQL, Redis, …) as
  separate Go modules
- OpenTelemetry-based observability and resilience building blocks
- `chassistest`: fake modules, lifecycle assertions and leak detection for
  services built on the chassis

It does **not** contain business logic, force an ORM or broker, or replace
Kubernetes, a service mesh or an API gateway.

## Planned usage

A service with one part implements `app.Service`:

```go
type orders struct{ db *sql.DB }

func (o *orders) Init(ctx context.Context) error  { /* open connections */ }
func (o *orders) Run(ctx context.Context) error   { /* work until ctx is cancelled */ }
func (o *orders) Close(ctx context.Context) error { /* release resources */ }

func main() {
    config.MustInit(config.WithFile("configs/service.yaml"), config.WithEnv("APP"))
    defer logger.MustInit()()

    if err := app.RunService(&orders{}, app.WithName("orders"), app.WithVersion(version)); err != nil {
        os.Exit(1)
    }
}
```

Several parts with their own readiness and rollback are modules on an App:

```go
func main() {
    // read file and env once; each module reads its own section
    config.MustInit(config.WithFile("configs/service.yaml"), config.WithEnv("APP"))

    svc := app.New(
        app.WithName("notification-service"),
        app.WithShutdownTimeout(30*time.Second),
    )

    svc.Register(
        logger.New("log"),
        sqlclient.InstallClientManager("sql"),
        httpserver.New("http-main", "http", apiRouter),
    )
    svc.RegisterOptional(redisclient.InstallClientManager("redis"))

    ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
    defer stop()

    if err := svc.Run(ctx); err != nil {
        log.Fatal(err)
    }
}
```

## Documentation

- [Architecture & roadmap](docs/architecture-plan.html)
- [Architecture decision records](docs/adr/)
- [Coding conventions](docs/CONVENTIONS.md)
- [Contributing](CONTRIBUTING.md)

## Development

Requires Go 1.26 or newer.

```sh
make check      # build, lint, test, vulnerability scan
make help       # list all targets
```
