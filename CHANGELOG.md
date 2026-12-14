# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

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
  start-up time. Only on a terminal by default (colored unless `NO_COLOR`);
  `app.WithBanner(bool)` forces it on or off.
- `app.Config`, the `app` config section (name, version, environment,
  datacenter, node, hostname, pod name/IP, address, instance ID). `app.New`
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
