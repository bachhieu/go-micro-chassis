# Concepts

## App

A process has one app, `app.Instance()`. It runs modules:

```text
Register → Validate → Init → Start → (running) → Stop
```

`chassis.New(a, transports...).Serve()` registers the transports after your
modules and runs the app until SIGINT or SIGTERM.

## Module

A module is anything with a lifecycle: a database pool, a worker pool, a
consumer, a server. [`app.Module`](../../app/interface.go) documents the
contract. In short:

- `Name` is unique in the app. `Category` groups the modules in the banner.
- `Validate` checks the config. It runs for every module before the first
  `Init`.
- `Init` gets resources and does not serve yet. If it fails, it releases what
  it took: `Stop` is not called.
- `Start` blocks while the module works and calls `ready()` once it can take
  work. A module without background work returns nil.
- `Stop` finishes the work in progress before the deadline of its context.
- `Check` is the health of a running module. The readiness probe calls it.

## Order

Modules start in registration order and stop in reverse. There is no
dependency graph: reading `main` tells you the order.

1. `observability`, so the others report to it.
2. Databases, caches, brokers, and the other clients: storage, login,
   notifications.
3. Worker pools, schedulers, consumers.
4. Transports, added by `chassis.New`. The first one is the public API: it
   starts last and stops first, while the admin server still answers.

Using a client before its manager is initialized returns `ErrClientNotReady`.

## Required and optional

| | `Register` | `RegisterOptional` |
| --- | --- | --- |
| Fails at startup | the app rolls back and exits | the app runs degraded; a failed `Init` is retried |
| Fails while running | the app stops | the app runs degraded |
| Unhealthy `Check` | `/readyz` answers 503 | `/readyz` still answers 200 |

Register a module as optional only if the code works without it.

## Client managers

`sqldb` and `redb` hold named clients. `main` installs the manager, any code
gets a client by name with `sqldb.GetClient("orders")`. It is the native
`*sql.DB` or `redis.UniversalClient`: nothing is hidden. See
[ADR 0003](../adr/0003-client-managers-and-module-ordering.md).

`storage/s3`, `auth/login`, `client/http`, `client/grpc` and the channels of `noti` work the same way, with one
difference: `main` registers their `Module()`, as in
`a.Register(s3.Module())`, then any code calls `s3.GetClient("media")`.

## Config

The config file is the run manifest: same binary, another file per
environment. It is `--config`, else `config.yaml`. Each module reads its own
section, such as `workers.emails` for `worker.New("emails")`. Secrets are
references, `${env:NAME}` or `${file:/path}`. An environment variable
overrides a key: `APP_LOG__LEVEL=debug` sets `log.level`. See
[ADR 0006](../adr/0006-config-loading.md) and the
[reference](../reference/config.md).

## Contract

Package `contract` is what callers see, whatever the transport: one response
format, numeric error codes whose first three digits are the HTTP status, and
paging. Declare errors once, return them from handlers.

## Failures

`Run` returns an `*apperr.AggregateError`: every failure with its module,
phase and code. A panic in `Validate`, `Init`, `Start` or `Stop` is such a
failure. A panic in a goroutine you start yourself kills the process unless
it is guarded by `app.Recover` or `app.Safe`.
