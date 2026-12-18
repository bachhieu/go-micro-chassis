# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- `httpserver.Route`: names the server span after the route that a mux of the
  service matched, also behind middleware that copies the request.
- `client/http` and `client/grpc` (their own Go modules): named clients of other
  services, from `clients.http.<name>` and `clients.grpc.<name>`, with a timeout, the
  trace, metrics, the request ID and slow call logs. `client/http` reads the response
  of `contract` and returns an `httpclient.Error`; `client/grpc` uses TLS by default
  and spreads the calls over the servers. Retries, of calls that are safe to repeat,
  and a circuit breaker are off by default.
- `brokers/outbox` (own Go module, ADR 0014): `Outbox.Add` writes a message in the
  transaction of the caller, for PostgreSQL and MySQL; the module `outbox.<name>`
  sends it through any `brokers.Publisher`, at least once, and deletes it. A message
  that cannot be sent does not hold up the others. `outbox.<name>.keep` keeps sent
  messages for a while, with `sent_at` set, to look into a problem.
- `brokers/inbox` (own Go module, ADR 0015): handles a message once, also when the
  broker delivers it again. `Inbox.Claim` records its ID in the transaction of the
  caller; `Inbox.Handler` opens the transaction itself. The module `inbox.<name>`
  forgets the messages older than `keep`. Metrics `chassis_inbox_messages_total` and
  `chassis_inbox_forgotten_total`.
- `schedulers.<name>.single_replica`: one replica at a time runs the jobs, the one
  that holds a lock in Redis. Metric `chassis_scheduler_leader`.
- `redb.Lock.Hold`: keeps a lock for as long as the work takes, and cancels the work
  when it is lost.
- `grpcserver.WithAuth`, `WithPublic` and `WithRole`: check the token and the roles of
  gRPC calls.
- `brokers/kafka` (own Go module): Kafka client (franz-go) as an app module
  (`kafka.<name>`): consumer groups with the offsets committed only up to the
  last message whose predecessors are done, dead letter topic, TLS and SASL,
  lag metric. `brokers.Message.Key` is the partition key.
- `brokers/nats` (own Go module): NATS client as an app module
  (`nats.<name>`). JetStream by default: durable consumers, deduplication by
  message ID, redelivery, poison messages dead-lettered after
  `max_deliveries`, lag and pending metrics. `jetstream: false` uses core
  NATS, at most once.
- `brokers/rabbitmq` (own Go module): RabbitMQ client (amqp091-go) as an app
  module (`rabbitmq.<name>`): confirmed and mandatory publishing, quorum or
  classic queues, dead letter queue, poison messages, reconnection, lag
  metric.
- `declare: true` on these three creates the missing topics, streams or
  queues; without it, a missing one fails `Init`.
- `brokers.Backlog.PendingKnown`: an adapter that cannot tell the number of
  pending messages leaves it false, and the pending metric is not reported.
- Packages `auth`, `auth/oidc` and `auth/login` (the last two are their own Go
  modules, ADR 0013). `auth/oidc` checks the tokens of Keycloak or another OpenID
  Connect provider; `httpserver.Authenticate` and `fiberserver.Authenticate` put
  the `auth.User`, with the Keycloak roles, into the context, and `RequireRole`
  checks them. `auth/login` logs people in with Keycloak, Google, Facebook,
  GitHub or another OpenID Connect provider; the session is up to the service.
- `storage/s3` (own Go module): upload, download, list, delete and presigned URLs
  for Amazon S3 and MinIO, with named clients from `storage.s3.<name>`.
- Package `crypto`: AES-256-GCM with keys from the config that can be replaced,
  bcrypt password hashes and HMAC-SHA256 signatures.
- `redb.Obtain` and `redb.ObtainWait`: a lock in Redis that one process holds at a
  time.
- Package `noti`: send email over SMTP (`noti/mail`), messages as a Telegram or
  Discord bot (`noti/telegram`, `noti/discord`) and push notifications through
  Firebase (`noti/firebase`, its own Go module). Each channel is a module with
  named clients from `noti.<channel>.<name>`: register `mail.Module()`, then
  `mail.GetClient("default")`. `noti.ErrRejected` marks the errors that a retry
  cannot fix. Metric `chassis_noti_send_duration_seconds`.
- Package `idempotency`: with `idempotency.enabled: true`, `transport/http` and
  `transport/fiber` answer a retry with the same `Idempotency-Key` with the
  stored response instead of running the handler again. The section lists the
  routes, such as `"POST /orders 72h"` with an optional TTL, under
  `routes.required` (400 without a key, 503 while the store fails) or
  `routes.optional` (the handler runs unchecked in both cases). The keys are in
  the Redis client `redis_client`, or in memory without one.
- `database/memdb`: keys with a TTL in the memory of the process, with a size
  limit.
- Environment variables override the process config: `APP_LOG__LEVEL=debug` sets
  `log.level`. Those without `__` are ignored.
- `app.lifecycle.drain_delay` (5s) and `app.WithDrainDelay`: once asked to stop,
  the app still serves for that long with `/readyz` at 503, so that load
  balancers stop sending requests first (ADR 0012). Set it to 0 for local runs
  and tests.
- Package `contract`: the convention between a service and its callers,
  whatever the transport. One response (`code`, `message`, `data`, `paging`),
  errors declared once with a numeric code whose first three digits are the
  HTTP status (`contract.NotFound(404001, "order not found")`), and paging by
  page or by cursor.
- `transport/http` and `transport/fiber`: `OK`, `Created`, `OKPage`,
  `OKCursor`, `PageRequest` and `CursorRequest`; `httpserver.HandlerFunc` is a
  handler that returns its error.
- `config`: `GetString`, `GetInt`, `GetInt64`, `GetFloat64`, `GetBool` and
  `GetDuration` take an optional default for a key that is not set:
  `config.GetInt("pool.size", 10)`.
- `config.UnmarshalWithTag` decodes a section into the config struct of another
  library, named by its own struct tag, such as `json`.
- CORS on `transport/http` and `transport/fiber`, from `servers.<name>.cors`.
  It is off without `allow_origins`.
- The banner shows the address of every transport and groups its lines
  in titled sections, transports last. It no longer shows `app.addr`.
- The banner shows `GOMEMLIMIT`, the soft memory limit of the Go runtime, or
  "none" when there is no limit.
- `app.Instance` sets the soft memory limit of the Go runtime to 80% of the memory
  limit of the container (cgroup v1 or v2), unless `GOMEMLIMIT` is set.
- Package `platform`: operating system, terminal and color detection, and the
  memory limit of the container.
- The app logs "module initialized" with how long Init took (`duration`) for
  every module.
- The app prints a separator line, such as "----- INIT -----", to stdout at
  each startup step: validate, init and ready.
- `logger/fluentd` (own Go module) and `logger/loki`: modules that also send the
  logs to Fluentd or Fluent Bit, and to Grafana Loki. They queue, batch and
  retry in the background: a server that is down never blocks or stops the
  service. Their sections are `log.sinks.fluentd` and `log.sinks.loki`.
  `logger/sink` is their common part; another log server needs only a
  `sink.Sender`. `chassis.log.dropped` counts the records not delivered.
- Slow logs, at warn level and never sampled. `servers.<name>.slow_threshold`
  (1s) marks an http, fiber or unary grpc request that took this long with
  `slow=true` in the access log, and logs it even with `access_log: false`.
  `sql.<name>.slow_threshold` (400ms) logs "slow query" with the text
  of the statement, without its arguments. 0 turns either off.
- `servers.<name>.access_log: false` turns the access log of an http, fiber or
  grpc server off. It is on by default.
- `transport/grpc`: option `WithConfig`, as `transport/http` has. `WithAddr` wins over `WithConfig` whatever their order.
- `transport.New` turns a server (http, fiber, grpc, admin) into the module that
  `chassis.New` runs.
- `contract.RequestIDFrom` returns the request ID, whatever the transport.
- Chassis self-observability metrics: `chassis.module.state` (one series
  per lifecycle state: created, initialized, running, stopping, stopped,
  failed), `chassis.lifecycle.transitions`, `chassis.startup.duration` and
  `chassis.shutdown.duration` per module, `chassis.registration.errors`
  (duplicate, after_run, invalid), `chassis.health.check.status` (set each
  time Health runs) and `chassis.version`. Transitions and registration
  errors are counted from the start, so those that happen before the
  metrics SDK is installed are not lost. The "module ready" and "module
  stopped" log entries carry `duration`. The logger built by `logger.Init`
  adds the chassis version (`chassis`) to every record;
  `buildinfo.Build.Chassis` reports it.
- `sqldb` and `redb` trace every database call as a child of the span in
  the context (otelsql, redisotel). Both report their pool metrics per
  client with the OTel semantic conventions: `db.client.connection.count`
  (state idle, used), `db.client.connection.limit`, and for redb
  `.pending_requests` and `.timeouts`, labeled with
  `db.client.connection.pool.name` and `db.system.name`; waits are
  `chassis.db.connection.waits` and `.wait_time`. sqldb also reports
  `db.client.operation.duration`. Argument values and Redis commands'
  arguments are never recorded; SQL text is, unless
  `sqldb.WithoutQueryText`. Pings (health checks) are not traced. New
  options `WithTracerProvider` and `WithMeterProvider` on both.
- `observability.logs` (off by default; `enabled`, `protocol` grpc|http,
  `endpoint`): exports the slog records over OTLP through the otelslog
  bridge, with the trace context, next to stdout and the log file. It is a
  sink of the logger (`logger.AddSink`, which sends a logger's records to
  another handler too): the OTLP records get the same level, sampling,
  context attributes (`request_id`, ...) and redaction (`redact_keys`) as
  the console. The root `config.yaml` now documents the whole
  `observability` section.
- `resilience/singleflight`: `Group[T].Do` coalesces concurrent calls
  with the same key; a caller that gives up does not cancel the shared
  call, and a panic is returned to every caller as an error.
  `resilience/timeout`: `Do`/`DoValue` bound one call within the caller's
  deadline (`ErrTimeout` wraps `context.DeadlineExceeded`) and `Reserve`
  keeps part of the budget for the work after the call.
- Consumer backlog metrics: `chassis.brokers.consumer.lag` and
  `chassis.brokers.consumer.pending`, queried from the broker on each
  collection through `brokers.Processor.RegisterBacklog`. The Redis
  Streams consumer reports its group's lag and pending entries (XINFO
  GROUPS; lag needs Redis 7).
- `observability.metrics.cardinality_limit` (default 2000, the SDK's):
  caps the series of each metric; extra attribute sets go to one
  `otel_metric_overflow="true"` series. `docs/metrics.md` sets the label
  policy and lists the chassis metrics with their labels.
- `observability/monitoring`: sample Grafana dashboard and Prometheus
  alerting rules (golden signals, chassis lifecycle, background work,
  dependencies, Go runtime).
- `app.lifecycle` config section: the startup, shutdown and health timeouts of
  the app can be set in the config file, next to `optional_retry`. The
  options (`app.WithStartupTimeout`, ...) win over it.
- Optional modules whose Init failed are retried while the app runs
  (backoff 1s doubling to 30s): once Init succeeds the module is started,
  leaves `Degraded` and gets its health check. `WithOptionalRetry`,
  `WithoutOptionalRetry` and the `app.lifecycle.optional_retry` config section
  (`enabled`, `initial`, `max`; the options win over it). Init of an
  optional module must be safe to call again after it failed.
- `examples/chassis-demo` (own Go module): a service using every part of
  the chassis (observability, sqldb, redb, worker, scheduler, admin, http)
  from one commented `config.yaml`, with a `migrate` command and a
  distroless `Dockerfile`; deployed by the k8s-manifest chart
  `helm/apps/chassis-demo`.
- `observability.metrics`: pushes the metrics over OTLP (`enabled`,
  `protocol` grpc|http, `endpoint`, `interval`), next to the Prometheus
  `Handler`; Stop pushes what is left.
- `resilience` (own Go module): `retry` (exponential backoff with jitter,
  `Permanent` and `WithRetryIf` classification, a time budget that honours
  the context deadline; cenkalti/backoff), `circuitbreaker` (sony/gobreaker;
  caller cancellations do not count as failures), `ratelimit` (token
  bucket, global or per key with idle eviction; x/time/rate) and `bulkhead`
  (concurrency cap that sheds load with `ErrFull`; x/sync/semaphore). None
  is applied by default.
- `brokers` (own Go module): the broker-neutral contract (`Message`,
  `Handler`, `Publisher`) and the processing every consumer shares: consumer
  and producer spans linked through the message headers, in-process retries,
  dead letters, panic recovery, `chassis.brokers.*` metrics, and a
  shutdown that waits for the handlers in flight and abandons the rest
  unacknowledged. Delivery is at least once.
- `brokers/redisstream` (own Go module): Redis Streams consumer group as
  an app module (`consumers.<name>`, client from `redb`), claiming of
  entries left pending by dead replicas, poison messages dead-lettered after
  `max_deliveries`, and a `Publisher` (XADD, optional MAXLEN).
- `brokers/mqtt` (own Go module): MQTT v5 client for EMQX and other
  brokers (paho.golang autopaho) as an app module (`mqtt.<name>`): QoS 1
  with manual acknowledgement, Receive Maximum as flow control, shared
  subscriptions, persistent sessions for redelivery, dead letter topic.
- `compose.yaml` runs EMQX 5.8 (MQTT on 11883); `CHASSIS_TEST_MQTT_URL`
  points the integration tests at it.

- Integration tests for `observability`: spans of an http server reach a
  Jaeger collector over OTLP with the caller's trace and the service name,
  and `/metrics` on the admin server serves the module, HTTP and resource
  metrics. `compose.yaml` runs Jaeger (OTLP on 14317/14318, query on 16686).
- Tracing: the http, fiber and grpc servers start a server span per request
  (`otelhttp`, gofiber `contrib/v3/otel`, `otelgrpc`; health probes are not
  traced) after the request ID and before the access log, reading the W3C
  `traceparent`; `WithTracerProvider`, `WithMeterProvider` and
  `WithPropagator` options. `observability` reads `observability.tracing`
  (`enabled`, `protocol` grpc|http, `endpoint`, `sampling_ratio`,
  parent-based), exports over OTLP, sets the W3C propagator and flushes
  spans on Stop.
- Metrics through the OpenTelemetry API (no-op until an SDK is installed):
  `chassis.module.up`, `chassis.degraded.modules`, `chassis.worker.*`,
  `chassis.scheduler.*`; `WithMeterProvider` on app, worker and scheduler;
  `chassistest.NewMetrics` reads them in tests.
- `admin`: admin server on `127.0.0.1:5000` by default (`servers.admin`):
  probes, `/buildinfo`, extra handlers such as `/metrics`, `/debug/pprof/`
  only with `pprof: true`.
- `observability` (own Go module): OTel metrics SDK with the Prometheus
  exporter, Go runtime and process collectors; `Handler()` serves
  `/metrics`.
- `httpserver.WithConfig`; JSON tags on
  `buildinfo.Build`.
- `database/sqldb` (package `sqldb`, own Go module): named SQL clients as
  `*sql.DB`, per ADR 0003. Each client picks its `driver`: `postgres` (pgx)
  or `mysql` (go-sql-driver/mysql).
  `InstallClientManager` installs the default manager and returns it as a
  module; `GetClient(name)` fails with `ErrClientNotFound`,
  `ErrClientNotReady` (before Init, after Stop) or `ErrManagerNotInstalled`.
  Config `sql.<name>` (`driver`, `dsn` as a `config.Secret`, pool limits,
  `connect_timeout`); Init pings every client, Stop closes them, `Check`
  pings them for health, replacing pooled connections the server has
  dropped (restart, failover) instead of reporting them unhealthy.
  `NewManager` and `ReplaceDefault` for tests.
- `sqldb` migrations: `Manager.Migrator(name, fsys)` applies
  `<version>_<name>.up.sql` files (usually an `embed.FS`) in order with
  `Up`, under a database lock (`pg_advisory_lock`, `GET_LOCK`) so concurrent
  jobs apply each once, and reports `Status` and `Version` from
  `schema_migrations`. Up only, no down migrations; a pending migration older
  than the applied version fails with `ErrOutOfOrderMigration`. PostgreSQL
  migrations run in a transaction. Meant for a `migrate` subcommand, never
  `Init`; `WithMinSchemaVersion(name, version)` makes `Init` fail with
  `ErrSchemaTooOld` when the database is behind the code.
- `database/redb` (package `redb`, own Go module): the same manager
  for go-redis `UniversalClient` (single node, cluster or Sentinel), config
  `redis.<name>`.
- `compose.yaml` with PostgreSQL, MySQL and Redis for local development;
  `make dev-up` / `make dev-down` start and remove them, and
  `make test-integration` runs the `integration` build tag tests of every
  module against them (also a CI job).
- `config`: secret references in string values: `${env:NAME}`,
  `${file:/path}` or a scheme added with `WithSecretProvider` (Vault, AWS,
  ...), whole or embedded (`postgres://app:${env:DB_PASSWORD}@db/orders`);
  `$${` escapes. `New` resolves them after merging every source and fails on
  any it cannot resolve (`ErrSecret`), naming the key and reference, never
  the value. `config.Secret` decodes like a string but prints, logs and
  encodes as `[REDACTED]`; `Reveal` returns the value.
- `scheduler`: cron jobs as an app module, on `github.com/robfig/cron/v3`
  schedules (five fields or `@daily`, `@every 30s`, ...). Jobs are added in
  code and overridden by name in `schedulers.<name>.jobs` (`schedule`,
  `timeout`, `overlap`, `enabled`); `location` sets the time zone.
  Overlapping runs follow `skip` (default), `allow` or `replace`; failures
  and panics are logged with the stack and passed to `WithErrorHandler`,
  never retried; `Stats` reports runs, failures, skips and the last success;
  `Stop` stops firing and waits for running jobs within the deadline.
- `worker`: a bounded pool of background workers as an app module. Config
  section `workers.<name>` (`size`, `queue_size`, `task_timeout`, `drain`);
  `Submit` waits for room within the caller's context, `TrySubmit` returns
  `ErrQueueFull`; tasks keep the caller's context values but not its
  cancellation; failures and panics are logged with the stack and passed to
  `WithErrorHandler`, never retried; `Stop` drains the queue (or drops it)
  within the shutdown deadline and reports dropped tasks.
- `chassistest`: `FakeModule` with configurable errors, delays, panics,
  health and runtime crash; `Recorder` and `AssertInitOrder` /
  `AssertStartOrder` / `AssertStopOrder`; `Start` runs an app for a test;
  `AssertDegraded`; `VerifyNone` / `VerifyTestMain` leak checks (goleak)
  that ignore lumberjack's file goroutine.
- `App.Running()`: closed once every module is ready; `Running` and `Done`
  are part of `app.Application`.
- Command `cmd/chassis`: `generate http-handler|consumer|migration`,
  `config docs`, `doctor`, `completion bash` and `version`. There is no
  `new`: the service template is not made yet.
- `chassistest.RunModuleContract` checks that a module behaves as the app
  expects. Every module of the chassis runs it.
- `docs/guide` (quick start, concepts, recipes, testing, local development,
  operations, security, adoption, releasing) and `docs/reference/config.md`,
  generated from the config structs. The Go programs in them are compiled by
  a test.
- `make dev` (hot reload), `dev-seed`, `dev-logs`, `bench-compare`, `soak`,
  `docs`, `docs-diff`, `api-diff`, `sbom`, `licenses` and `release-check`.
- A workflow that checks a release tag and drafts its release with an SBOM.
- `examples/chassis-demo/kubernetes.yaml`: sample manifests.
- Benchmarks of the lifecycle and of the HTTP middleware, with a baseline in
  `docs/benchmarks`.

### Fixed

- `worker`, `scheduler` and `brokers`: the duration histograms have buckets in
  seconds, from 5ms to 5min. The default ones put everything under 5s in the
  same bucket, so the percentiles were wrong.
- `observability`: a collector that is down no longer fails the shutdown. The
  last flush takes at most 5s (before: 10s per signal), what could not be
  exported is logged as a warning and the process exits with 0 instead of 1.
- `observability`: calling `Stop` again no longer returns "reader is shutdown".
- `worker` and `scheduler`: calls of `Stop` at the same time no longer panic.
- The logger redacts keys that contain `api-key`, such as `X-Api-Key`.
- `transport/http`: a request canceled because its client is gone is a 499
  (`contract.StatusClientGone`) in the logs, metrics and traces, not a 500, and
  logs no error. `idempotency` does not store it.
- The health report lists an optional module that failed while running once, not
  also as healthy.
- `scheduler`: the console format shows the `module` and `job` of "scheduled job
  failed".
- `transport/fiber`: a `fiber.NewError` with a 5xx status is logged.
- `config.UnmarshalKey` panicked when a field of type `map[string]any` was nil by
  default and the section set it.
- `transport/fiber` logs "fiber server listening" with its address, as http and
  grpc do.
- `transport/fiber` is ready only once its port is bound: with the port in use,
  the app no longer reports that it runs.
- `transport/fiber`: the request ID kept by a task after the response is no
  longer overwritten by the next request.
- `transport/fiber`: the access log no longer reads a streamed response, which
  held server-sent events back until the end. It logs `bytes=-1` when the size is
  unknown.
- Records logged with the request context in a handler carry the request
  ID (`request_id`) on every transport; before, only the access log did.
  A context attribute whose key the record already has is not added twice.
- `observability`: with `protocol: http`, spans were posted to the
  endpoint itself instead of `<endpoint>/v1/traces`.
- `app.Instance` called concurrently raced on the flag parsing and the config
  setup; the setup now runs once per process.

### Changed

- `transport/http`: the server span is named after the matched route
  (`POST /orders/{id}`) and carries it in `http.route`, instead of `POST /` for every
  request behind the health probes.
- `client/http`: client spans are named after the method and the client
  (`POST catalog`).
- `database/sqldb`: a statement whose context has no span makes no span: a
  background poll no longer makes a trace per statement. Slow statements are still
  logged.
- **Breaking:** the module `messaging` is now `brokers`, with its adapters
  `brokers/redisstream` and `brokers/mqtt`: update the import paths. The
  metrics `chassis_messaging_*` are now `chassis_brokers_*`: update the
  dashboards and the alerts. The config sections and the OpenTelemetry
  attributes `messaging.*` keep their names. An adapter that reports pending
  messages must set `Backlog.PendingKnown`.
- **Breaking:** new default addresses: `transport/http` `:3000` (was `:5000`),
  `transport/grpc` `:50051` (was `:9090`) and `admin` `127.0.0.1:5000` (was
  `127.0.0.1:9090`). gRPC and admin used the same port. Update the probes and the
  Prometheus scrape of a service that sets no `addr`.
- **Breaking:** `app.lifecycle.shutdown_timeout` is 25s by default (30s before)
  and includes the drain delay. A value of 5s or less needs a shorter
  `drain_delay`, else the app does not start.
- **Breaking:** the `json` format writes durations as text, such as `"525µs"`,
  as `text` and `console` do, instead of nanoseconds. So do the log file and
  the sinks (Fluentd, Loki, OTLP).
- **Breaking:** the clients of `sqldb` and `redb` sit directly under their
  section: `sql.<name>` and `redis.<name>` instead of `sql.clients.<name>` and
  `redis.clients.<name>`. A config with the old level fails at startup.
- **Breaking:** a process has one App: `app.Instance` replaces `app.New` and
  returns the same App on every call. An App runs once, so a test binary can
  run one App.
- **Breaking:** errors returned by handlers are answered by the convention of
  `contract`. `transport/fiber` answers JSON instead of text, also for unknown
  routes and panics; `transport/http` answers JSON for panics. An error that is
  neither a `contract.Error` nor an error of the framework is answered as
  "internal server error" and logged: before, fiber and gRPC sent its text to
  the client. A gRPC handler that returns such an error now gives `Internal`
  instead of `Unknown`.
- **Breaking:** `brokers`: a message whose handler returns a
  `contract.Error` 4xx is not retried, except 429: it goes to the dead letter
  destination at once, or is dropped with an error log without one.
- **Breaking:** `chassis.New` takes `transport.Transport`: wrap each server, as in
  `chassis.New(a, transport.New(srv))`. `chassis.Transport` and `MockTransport`
  are removed.
- **Breaking:** `transport/fiber` has no options and answers the probes by itself.
  It reads `servers.fiber` instead of `servers.http`, with every key of
  `fiber.Config`, and listens on `:3000` by default instead of `:8080`, without
  falling back to `app.addr`.
- **Breaking:** `RequestIDFrom` of the transports is now
  `contract.RequestIDFrom`, and `app.ServersSection` is removed.
- **Breaking:** `/readyz` of `transport/http` and `transport/fiber` answers only
  "ok" or "unavailable", so clients do not see the modules. The admin server and
  `httpserver.WithHealthReport` keep the JSON report.
- **Breaking:** the first read loads the process config: the file given by
  `--config`, else `config.yaml`, else an empty config. `config.Init`,
  `config.MustInit` and `ErrNotInitialized` are removed. The `--config` flag
  moves from `app` to `config`.
- **Breaking:** the process config ignores a key that matches no field.
  `config.New` still reports it.
- **Breaking:** `transport/http`, `transport/fiber` and `transport/grpc` log
  with the logger of the process and use the global OpenTelemetry providers.
  `WithLogger`, `WithTracerProvider`, `WithMeterProvider` and `WithPropagator`
  are removed, and `AccessLog` and `Recover` of http and fiber no longer take
  a logger.
- **Breaking:** `transport/http`: `Serve` before `Init` returns an error, as
  fiber and grpc do. `chassis.Service` always calls `Init`.
- On the three transports, `WithAddr("")` is the same as no `WithAddr`: the
  address of the config is used.
- **Breaking:** `app.Module` has a new method `Category() string`, such as
  "database". The banner groups the modules by it.
- **Breaking:** `Validate` and `Check` are methods of `app.Module`;
  `app.Validator` and `app.HealthChecker` are removed. A module without
  anything to validate or check returns nil. The health report lists every
  module that runs.
- **Breaking:** `contract.LogAccess` is replaced by `contract.AccessLog`, which
  the `AccessLog` middleware of `transport/http` and `transport/fiber` take.
- **Breaking:** `WithoutAccessLog` is removed from `transport/http` and
  `transport/grpc`: set `access_log: false`. A config given with `WithConfig`
  has it off unless it starts from `DefaultConfig`.
- **Breaking:** `WithLogger` is removed from `admin`, `worker`, `scheduler`,
  `database/sqldb`, `database/redb`, `brokers`, `brokers/mqtt`,
  `brokers/redisstream` and `resilience/circuitbreaker`: they log with the
  logger of the process, which `logger.SetDefault` replaces.
- **Breaking:** one name per log field in every module. `took` and `started_in`
  are now `duration`; `error` is `err`; `server`, `consumer`, `pool`, `scheduler`
  and `check` are `module`. The labels of the metrics do not change.
- **Breaking:** the console log format hides the attributes every record repeats
  (`chassis`, `service`, `version`, `env`, `instance`) and those of the context
  except `request_id`. `log.context.enable: true` shows them all and
  `log.context.extend` some. The setting no longer applies to `json` and `text`,
  which always write everything.
- **Breaking:** the process has one logger. `logger.Debug/Info/Warn/Error`
  and `logger.With` write with it, and `logger.SetDefault` replaces it.
  `app.Instance` adds `service`, `version`, `env` and `instance` to every record of
  the process, not only to those of the app. `app.WithLogger` and the logger
  parameter of `health.NewChecker` are removed.
- The `app starting` record is removed. The banner shows the modules and the
  app config and build fields it had: host, node, pod, chassis version, commit
  time.
- **Breaking:** remove `app.Config.Merge`.
- **Breaking:** remove `app.WithMeterProvider`: the app metrics go to the global
  meter provider.
- **Breaking:** `app.Instance` panics when the `app` config section is invalid, as
  it does for a config file it cannot load. `Run` returned the error before.
- **Breaking:** `logger.Init` and `logger.MustInit` no longer return a close
  function: call `logger.Close`. The app calls it when `Run` returns, also for
  a log file that `main` opened.
- **Breaking:** the `migration applied` record of `sqldb` has the migration in
  `migration_version`; `version` is the service version.
- Colors of the console log format and of the banner: on Windows, ANSI codes
  are turned on in the console first, and colors are off where that fails.
  `TERM=dumb` turns colors off, as `NO_COLOR` does.
- A logger derived from `logger.Default()` with `With` keeps writing with
  the `slog.Default()` of each call, instead of the one at `With` time, so
  a handler installed later (OTLP log export) gets the app's records too.
- **Breaking:** the logger reads `trace_id` and `span_id` from the
  OpenTelemetry span in the context; `logger.WithTrace` and
  `logger.TraceFrom` are removed.
- App metrics are registered once startup succeeds, so a metrics SDK
  installed by a module during Init (observability) receives them.
- `examples/orders` is its own Go module and the M3 sample service: orders
  in PostgreSQL through `sqldb` (required, `WithMinSchemaVersion`), a
  read-through Redis cache through `redb` (optional: the service runs
  degraded without it), embedded migrations and a `migrate up|status`
  subcommand. It reads `examples/orders/config.yaml` by default; run
  `make dev-up` first. `compose.yaml` creates its `orders` database.
- Transports read their config from `servers.<name>` instead of the
  top-level `<name>` section (breaking): move `http:`, `grpc:`, `fiber:`,
  `http-main:`, … under `servers:`. The section name is
  `app.ServersSection`.
- `app` split into sub-packages (breaking): lifecycle errors, phases,
  codes and sentinels move to `app/apperr` (`apperr.Error`,
  `apperr.AggregateError`, `apperr.CodePanic`, `apperr.ErrDuplicateModule`,
  …); health types to `app/health`; build info to `app/buildinfo`. The
  banner and the module registry move to `app/internal`.
- `logger` has one logging API, `logger.Logger` (breaking): the package-level
  helpers `logger.L`, `logger.With`, `logger.Debug/Info/Warn/Error`, their
  `…Context` variants and `logger.Log` are removed. Use the injected `Logger`
  or `logger.Default()`.

### Added

- `app/health`: `Checker` runs the checks of `HealthChecker` modules in
  parallel with a timeout (2s) and caches results (3s); `Aggregate` gives
  healthy / degraded / unhealthy; a `Report` encodes to JSON without error
  messages; `Prober` is what transport probes ask.
- Transports take a `health.Prober`: `/startupz` added, `/readyz` answers
  the JSON report; gRPC adds the `startup` health service.
- `app/buildinfo`: `buildinfo.Read()` gives commit, commit time, dirty flag and Go version from
  `debug.ReadBuildInfo`; logged at start and shown in the banner. The
  module version fills `Config.Version` when unset.
- `logger.Logger` interface (`Debug/Info/Warn/Error(ctx, ...)`, `With`,
  `Enabled`); `logger.New` returns it, `logger.NewSlog` the `*slog.Logger`.
  `FromSlog`, `Default`, `Nop`, `NewStdLog`. The app, health checker and
  transports log through it: their `WithLogger` options take a
  `logger.Logger` (breaking).
- `log.context` (`enable`, `extend`): context attributes always go to the
  log file; the console gets all of them when `enable` is true (default),
  else only the keys in `extend`.
- Logger: `log.sampling` keeps one in N records of listed messages (warn
  and above always kept); `logger.WithTrace` adds `trace_id` / `span_id`.
  The log file is closed when `Run` returns.

- `transport/grpc` (own module, package `grpcserver`): gRPC server as a
  `chassis.Transport`; config section `grpc` (addr, reflection); request
  ID, access log and recovery interceptors; `WithHealth` serves
  `grpc.health.v1` (service "" = readiness, "liveness" = liveness);
  `Shutdown` uses `GracefulStop` and falls back to `Stop` at the deadline.
- `transport/fiber` (own module, package `fiberserver`): Fiber v3 server as a
  `chassis.Transport` with the same config keys, middleware and
  `/healthz` `/readyz` probes as `transport/http`.
- `go.work` with the core and adapter modules; `make` targets and CI run in
  every module.

- `transport/http` (package `httpserver`): net/http server that implements
  `chassis.Transport`. Reads the config section named after the server
  (`http` by default: addr and read header / read / write / idle timeouts)
  in `Init`, falls back to `app.addr`; binds in `Serve`, drains in
  `Shutdown`. Request ID, access log and recovery middleware; `WithHealth`
  serves `/healthz` and `/readyz` from `App.Live` / `App.Ready`.
- `chassis.New(app, transports...)` takes several transports: the first is
  the main one and starts last, stops first. A transport with an
  `Init(ctx) error` method gets it called in the Init phase.

- `app.WithTotalStartupTimeout`: limit on the whole startup; when it passes
  the module being started fails with `ErrStartupTimeout` (optional ones
  too) and the app rolls back.
- `App.Ready()` (true only while running) and `App.Live()` (true until `Run`
  returns, also during shutdown) for readiness and liveness probes.
- `StateFailed`: the final state when `Run` returns an error.

- Repository skeleton: Go module, draft `Module` contract, CI, lint and
  vulnerability scanning.
- Architecture and roadmap document (`docs/architecture-plan.html`).
- `config` package: global config initialized once (`Init`/`MustInit`; later
  calls are ignored with a warning) from
  YAML/JSON files, `PREFIX_A__B` environment variables, defaults and
  overrides with fixed precedence; modules read typed sections with
  `UnmarshalKey` (validated, strict on unknown keys); Viper-style `Get*`
  accessors; `New`/`ReplaceCfg` for tests (ADR 0006).
- `logger` package: configures the standard `slog` default logger from the
  `log` config section (level, json/text/console with colored levels, source);
  logs to stdout with an
  optional rotating file (lumberjack) with its own level and format
  (default info, json; never colored); redacts values of sensitive keys;
  `WithAttrs` adds context attributes to every record logged with that ctx;
  helpers `Debug`/`Info`/`Warn`/`Error`, their `…Context(ctx, …)` variants,
  `Log`, `With`, `L` forward to
  `slog.Default()` and keep the caller as source.
- Root package `chassis`: `Service` (an `app.Application` and a
  `Transport`) built with `New(app, transport)`; `Service.Serve()` registers
  the transport last, runs the app until SIGINT/SIGTERM and stops the
  transport first. `Transport` (Name, Serve, Shutdown) and `MockTransport`,
  which serves nothing, until real HTTP/gRPC transports exist.
- `app.Application`: the lifecycle API of an App, implemented by `*app.App`.
- `app` package, `App` lifecycle engine: `New` with options (name, version, logger,
  startup/shutdown timeouts), `Register` / `RegisterOptional`, blocking
  `Run(ctx)`, idempotent `Shutdown(ctx)`, `State`, `Done`, `Err`, `Degraded`.
  Modules run in registration order and stop in reverse; startup failure of
  a required module stops every initialized module; optional failures
  degrade the app; panics are recovered; per-module startup timeout and
  global shutdown timeout.
- Start-up banner printed once every module is ready: logo, service, version,
  environment, datacenter, address, instance, PID, GOMAXPROCS, Go version, modules and
  start-up time. Only when stdout is a terminal (colored unless `NO_COLOR`).
- `app.Config`, the `app` config section (name, version, environment,
  datacenter, node, hostname, pod name/IP, address, instance ID). `app.Instance`
  resolves it from options,
  then the `app` config section, then Kubernetes Downward API variables
  (`POD_NAME`, `POD_IP`, `NODE_NAME`, also `K8S_*`), then the OS host name
  and a random instance ID; `App.Config()` returns it, every module gets it
  with `app.ConfigFromContext(ctx)`, and app log lines carry service,
  version, env and instance.
- `app.Recover(&err)` and `app.Safe(fn)` turn panics in goroutines started by
  modules into errors with the stack kept apart; App logs that stack when
  the error is returned from `Start`.
- Lifecycle error model in `app`: `Error` (module, phase, code,
  cause, rollback errors, panic stack kept out of `Error()`), pattern
  matching with `errors.Is(err, &Error{Code: ...})`, `slog.LogValuer`;
  `AggregateError` with `HasModule` / `ByPhase`; sentinels
  (`ErrAlreadyRunning`, `ErrStartupTimeout`, `ErrShutdownTimeout`, …).
- Module registry (internal to `app`): registration order, required/optional
  criticality, duplicate-name detection, atomic batch add, seal after run.

### Removed

- `DependencyProvider` from the draft `Module` contract: modules run in
  registration order (ADR 0003).
