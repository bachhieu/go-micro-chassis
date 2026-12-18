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

## [auth/login/v0.1.0] - 2026-12-19

### Added

- First release: logs people in with Keycloak, Google, Facebook, GitHub or
  another OpenID Connect provider (PKCE, state, nonce) and returns an
  `auth.User`; named clients from `auth.login.<name>`. The session is up to the
  service.

## [auth/oidc/v0.1.0] - 2026-12-19

### Added

- First release: checks the Bearer tokens of Keycloak or another OpenID Connect
  provider (signature, issuer, audience, expiry) and reads the Keycloak roles,
  for `Authenticate` and `RequireRole` of `transport/http` and
  `transport/fiber`. Section `auth.oidc`.

## [database/redb/v0.1.0] - 2026-12-19

### Added

- First release: named go-redis clients (single node, cluster or Sentinel) as a
  module, from `redis.<name>`, with `InstallClientManager` and `GetClient`;
  tracing without command arguments, pool metrics, and locks (`Obtain`,
  `ObtainWait`, `Lock.Hold`).

## [database/sqldb/v0.1.0] - 2026-12-19

### Added

- First release: named `*sql.DB` clients for PostgreSQL (pgx) and MySQL as a
  module, from `sql.<name>`, with `InstallClientManager` and `GetClient`;
  tracing, operation and pool metrics, slow query logs, up migrations under a
  database lock and `WithMinSchemaVersion`.

## [logger/fluentd/v0.1.0] - 2026-12-19

### Added

- First release: sends the logs to Fluentd or Fluent Bit in the background,
  from `log.sinks.fluentd`; a server that is down never blocks the service.

## [noti/firebase/v0.1.0] - 2026-12-19

### Added

- First release: push notifications through Firebase Cloud Messaging (`Send`,
  `SendMulticast`, `ErrUnregistered`), with named clients from
  `noti.firebase.<name>`.

## [observability/v0.1.0] - 2026-12-19

### Added

- First release: installs the OpenTelemetry SDK for the process: traces over
  OTLP with the W3C propagator, metrics through the Prometheus exporter
  (`Handler`) or OTLP push, logs over OTLP through the logger, a cardinality
  limit, and a sample Grafana dashboard and Prometheus rules in `monitoring/`.

## [resilience/v0.1.0] - 2026-12-19

### Added

- First release: `retry`, `circuitbreaker`, `ratelimit`, `bulkhead`,
  `singleflight` and `timeout`. None is applied by default.

## [storage/s3/v0.1.0] - 2026-12-19

### Added

- First release: upload, download, list, delete and presigned URLs for Amazon
  S3 and MinIO, with named clients from `storage.s3.<name>`.

## [transport/fiber/v0.1.0] - 2026-12-19

### Added

- First release: a Fiber v3 server wrapped by `transport.New`, with the same
  request ID, tracing, access log, probes, `contract` responses, CORS,
  authentication and idempotency as `transport/http`.

## [transport/grpc/v0.1.0] - 2026-12-19

### Added

- First release: a gRPC server wrapped by `transport.New`, with request ID,
  logging, panic recovery and tracing interceptors, the gRPC health service,
  `contract` errors as gRPC codes, and `WithAuth`, `WithPublic` and `WithRole`.

## [brokers/v0.1.0] - 2026-12-19

### Added

- First release: the broker-neutral contract (`Message`, `Handler`,
  `Publisher`) and the processing every adapter shares: at least once
  delivery, retries, dead letters, panic recovery, tracing through the message
  headers, metrics and backlog.

## [client/grpc/v0.1.0] - 2026-12-19

### Added

- First release: named gRPC clients of other services from
  `clients.grpc.<name>`, with TLS by default, a timeout, tracing, metrics, the
  request ID and slow call logs; retries and a circuit breaker are off by
  default.

## [client/http/v0.1.0] - 2026-12-19

### Added

- First release: named HTTP clients of other services from
  `clients.http.<name>`, with a timeout, tracing, metrics, the request ID and
  slow call logs, reading `contract` responses into an `httpclient.Error`;
  retries and a circuit breaker are off by default.

## [brokers/kafka/v0.1.0] - 2026-12-19

### Added

- First release: a Kafka client (franz-go) as a module, from `kafka.<name>`:
  consumer groups, dead letter topic, TLS and SASL, lag metric, and `declare`
  to create missing topics.

## [brokers/mqtt/v0.1.0] - 2026-12-19

### Added

- First release: an MQTT v5 client (paho.golang) as a module, from
  `mqtt.<name>`: QoS 1 with manual acknowledgement, shared subscriptions,
  persistent sessions and a dead letter topic.

## [brokers/nats/v0.1.0] - 2026-12-19

### Added

- First release: a NATS client as a module, from `nats.<name>`: JetStream by
  default (durable consumers, deduplication, dead letters after
  `max_deliveries`, lag), or core NATS with `jetstream: false`.

## [brokers/rabbitmq/v0.1.0] - 2026-12-19

### Added

- First release: a RabbitMQ client (amqp091-go) as a module, from
  `rabbitmq.<name>`: confirmed publishing, quorum or classic queues, dead
  letter queue, reconnection and lag metric.

## [brokers/redisstream/v0.1.0] - 2026-12-19

### Added

- First release: a Redis Streams consumer group as a module, from
  `consumers.<name>` with a client of `database/redb`, claiming of entries left
  by dead replicas, dead letters, and a `Publisher`.

## [brokers/outbox/v0.1.0] - 2026-12-19

### Added

- First release (ADR 0014): `Outbox.Add` writes a message in the transaction
  of the caller, for PostgreSQL and MySQL; the module `outbox.<name>` sends it
  through any `brokers.Publisher`, at least once.

## [brokers/inbox/v0.1.0] - 2026-12-19

### Added

- First release (ADR 0015): handles a message once, also when the broker
  delivers it again, by recording its ID in the transaction of the handler;
  the module `inbox.<name>` forgets the messages older than `keep`.
