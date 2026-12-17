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
- HTTP (`net/http` or Fiber) and gRPC servers, with CORS and idempotency keys
- Databases and brokers: PostgreSQL, MySQL, Redis, Redis Streams, Kafka, NATS,
  RabbitMQ and MQTT/EMQX
- Token checks and logins (Keycloak, Google, …), S3 storage, encryption, and
  notifications by email, Telegram, Discord and Firebase
- OpenTelemetry-based observability and resilience building blocks
- Background work: worker pools and cron jobs
- `chassistest`: fake modules, lifecycle assertions and leak detection for
  services built on the chassis

An adapter with a driver of its own is a separate Go module, so a service only
downloads what it uses.

It does **not** contain business logic, force an ORM or broker, or replace
Kubernetes, a service mesh or an API gateway.

## Usage

```go
func main() {
	// Loads --config, else config.yaml, and sets up the logger.
	a := app.Instance(app.WithName("orders"), app.WithVersion(version))
	defer logger.Close()

	db, err := sqldb.InstallClientManager() // section sql
	if err != nil {
		panic(err)
	}
	cache, err := redb.InstallClientManager() // section redis
	if err != nil {
		panic(err)
	}
	_ = a.Register(db)            // required: the service stops without it
	_ = a.RegisterOptional(cache) // optional: the service runs degraded

	// Transports start after the modules, stop before them, and run until
	// SIGINT or SIGTERM.
	api := transport.New(httpserver.New(routes(), httpserver.WithHealth(a)))
	if err := chassis.New(a, api).Serve(); err != nil {
		os.Exit(1)
	}
}

func routes() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /orders/{id}", httpserver.HandlerFunc(getOrder))
	return mux
}

func getOrder(w http.ResponseWriter, r *http.Request) error {
	db, err := sqldb.GetClient("master") // section sql.master
	if err != nil {
		return err
	}
	// ... query db with r.Context()
	return httpserver.OK(w, order)
}
```

[`examples/serve`](examples/serve) is the smallest service,
[`examples/chassis-demo`](examples/chassis-demo) one that uses every part.
[`config.yaml`](config.yaml) documents every config key. The
[quick start](docs/guide/quick-start.md) builds a first service step by step.

## Documentation

- [Guide](docs/guide/README.md): quick start, concepts, recipes, testing,
  operations, security, adoption, releasing
- [Config reference](docs/reference/config.md)
- [Architecture, as built](docs/architecture.html) and the [original plan](docs/architecture-plan.html)
- [Logging](docs/logging.md) and [metrics](docs/metrics.md) conventions
- [Architecture decision records](docs/adr/)
- [Coding conventions](.agents/context/go-style.md) and [testing](.agents/context/testing.md)
- [Contributing](CONTRIBUTING.md)

## Development

Requires Go 1.26 or newer.

```sh
make check      # build, lint, test, vulnerability scan
make dev-up && make test-integration  # integration tests on real databases and brokers (Docker)
make dev        # run examples/chassis-demo, restart it on change
make help       # list all targets
```
