# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.1.0] - 2026-12-19

The first release of the core module, `github.com/bachhieu/go-micro-chassis`.
Before v1, a minor version may break the API.

### Added

- Package `chassis`: `chassis.New(app, transport.New(server)...).Serve()` runs
  the app until SIGINT or SIGTERM; the first transport is the public API.
- Package `app`, the lifecycle engine: one `App` per process (`app.Instance`),
  modules registered with `Register` or `RegisterOptional`, Validate, Init and
  Start in registration order and Stop in reverse (ADR 0003); `Module.Start`
  blocks and calls `ready()`. Rollback when the startup fails, startup and
  shutdown timeouts, panics turned into errors, retry of the Init of optional
  modules while the app runs, and a drain delay (5s) with `/readyz` at 503
  before the transports stop (ADR 0012). Section `app.lifecycle`; the soft
  memory limit of the Go runtime is set to 80% of the container limit.
- `app/health` (checks run in parallel with a timeout and a cache, healthy,
  degraded or unhealthy), `app/apperr` (the lifecycle error model) and
  `app/buildinfo` (version, commit and chassis version, without `-ldflags`).
- Package `contract`: one response (`code`, `message`, `data`, `paging`),
  errors declared once with a code whose first three digits are the HTTP
  status, paging by page or by cursor, and the request ID.
- Package `config`: the config file is the run manifest. It loads itself on the
  first read (`--config`, else `config.yaml`, ADR 0006), environment variables
  such as `APP_LOG__LEVEL` override it, `UnmarshalKey` validates a section,
  `${env:...}` and `${file:...}` reference secrets, and `config.Secret` never
  prints its value.
- Package `logger`: one slog logger for every module, in console, JSON or text
  format, to stdout and a rotated file, with context attributes (`request_id`,
  `trace_id`), sampling, redaction of sensitive keys and slow request and query
  logs. `logger/loki` sends the logs to Grafana Loki; `logger/sink` is the
  common part of such modules.
- Transports: `transport.New` turns a server into a module. `transport/http`
  (net/http) with request ID, tracing, access log, panic recovery, health
  probes outside the middleware, `contract` responses, CORS (`transport/cors`),
  authentication with an `auth.Authenticator` and roles. `admin`: probes,
  `/buildinfo`, `/metrics` and pprof, on loopback by default.
- `worker` (a bounded pool of background tasks) and `scheduler` (cron jobs,
  with `single_replica` through a Redis lock), both modules with metrics.
- `idempotency`: a retry with the same `Idempotency-Key` gets the stored
  response, on the routes listed in the config, with the keys in Redis or in
  `database/memdb` (keys with a TTL in the memory of the process).
- `auth` (the caller, whatever the provider, ADR 0013), `crypto` (AES-256-GCM
  with replaceable keys, bcrypt, HMAC-SHA256), `noti` with `noti/mail`,
  `noti/telegram` and `noti/discord`, and `platform` (OS, terminal and memory
  limit of the container).
- Self metrics of the chassis (`chassis.module.state`,
  `chassis.startup.duration`, `chassis.degraded.modules`, worker, scheduler,
  ...) through the OpenTelemetry API: a no-op until the `observability` module
  installs an SDK.
- `chassistest`: fake modules, lifecycle order assertions, an app run in a
  test, goroutine leak checks, metric reads and `RunModuleContract`.
- Command `cmd/chassis`: `generate http-handler|consumer|migration`,
  `config docs`, `doctor`, `completion bash` and `version`.
- Guides in `docs/guide`, the config reference, ADRs, a sample `config.yaml`
  with every section, `compose.yaml` for local development, benchmarks with a
  baseline, and a release workflow that drafts a GitHub release with an SBOM.

The adapters, each its own Go module, are released with their own tags and
sections: `database/sqldb`, `database/redb`, `brokers`, `brokers/kafka`,
`brokers/nats`, `brokers/rabbitmq`, `brokers/mqtt`, `brokers/redisstream`,
`brokers/outbox`, `brokers/inbox`, `transport/fiber`, `transport/grpc`,
`client/http`, `client/grpc`, `observability`, `resilience`, `logger/fluentd`,
`storage/s3`, `auth/oidc`, `auth/login` and `noti/firebase`.

### Known limitations

- The http and Fiber servers serve plain text: end TLS at the ingress or the
  mesh. `redb` has no TLS setting.
- `transport/http` does not limit the size of a request body: use
  `http.MaxBytesReader` in the handler.
- The admin server has no authentication: keep it on loopback or behind a
  NetworkPolicy.
- A token is valid until it expires: revoked tokens are not detected.
- There is no rate limit per user, no encryption of response bodies and no
  OpenAPI support.
- `sqldb` migrations go up only.
- The bodies stored by `idempotency` are not encrypted.
- There is no service template (`chassis new`).
- The sample Grafana dashboard and Prometheus rules were not loaded into a real
  Grafana and Prometheus.
- Tags and release artifacts are not signed.
