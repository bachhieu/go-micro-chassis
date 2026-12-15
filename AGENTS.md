# AGENTS.md

Guidance for AI coding agents (and humans) working in this repository.

## Project

`go-micro-chassis` is a modular application runtime and infrastructure toolkit
for Go microservices: lifecycle orchestration, config, logging, health,
transport and infrastructure adapters, observability, and a first-class test
harness. It is **not** a web framework and contains no business logic.

- Module path: `github.com/bachhieu/go-micro-chassis`
- Root package `chassis` serves a service:
  `chassis.New(app, transport).Serve()`.
  Everything to build the app is in package `app`: `app.New(...)`, the
  `Application` interface, the `Module` contract, `Config`, lifecycle errors.
- Status: **Phase 0 — foundation**. The public API is a draft; breaking changes
  are expected before v1.0.

The design source of truth is [`docs/architecture-plan.html`](docs/architecture-plan.html).
Read the relevant section before changing lifecycle, module contracts, errors
or security behavior. Decisions still open are listed in its section 1.2
("Quyết định còn mở"); do not silently decide them in code — raise them.

## Layout

```
service.go            root package chassis: Service (app + transports), New, Serve
transport.go          Transport interface; MockTransport until real transports exist
examples/             serve/ (app + db module + mock transport)
app/                  Application interface, App lifecycle engine (New, Register, Run, Shutdown, banner);
                      Module contract and ordered registry; Config (the "app"
                      section: name, version, environment, datacenter, node, host,
                      pod, address, instance ID; passed to modules via ctx);
                      lifecycle errors (Error, AggregateError, codes, sentinels);
                      Recover / Safe for module goroutines
  examples/           modules/ (App with two modules), config/, errors/
config/               package config instance (cfg): Init once, UnmarshalKey / Get* (ADR 0006)
  examples/           example: load config and log it
transport/http/       package httpserver: net/http server as a Transport; config section
                      named after the server, request ID / access log / recovery
                      middleware, /healthz and /readyz from app.Ready/Live
  examples/           API + admin server with health probes
transport/grpc/       own go.mod; package grpcserver: gRPC server as a Transport, request ID /
                      access log / recovery interceptors, grpc.health.v1 from app.Ready/Live,
                      GracefulStop then Stop at the deadline
transport/fiber/      own go.mod; package fiberserver: Fiber v3 (fasthttp) server as a Transport,
                      same middleware and probes as transport/http
go.work               workspace of the core and adapter modules; make targets run in each
logger/               configures slog.Default from the "log" section: json/text/console,
                      stdout + optional rotating file, redaction, context attrs
  examples/           example: init logger and log a few records
docs/
  architecture-plan.html  design and roadmap
  adr/                    architecture decision records
  CONVENTIONS.md          coding conventions (errors, context, logging, tests)
.github/              CI, templates, dependabot
```

Implementation details that are not public API yet live under `internal/`.

Planned packages (create only when implemented, no empty packages):
`health/`, `security/`, `chassistest/`. Adapters with
external drivers (`database/*`, `messaging/*`, `transport/grpc`,
`observability/*`, `storage/*`) each get their **own `go.mod`** and are listed
in `go.work`. Until the core is tagged, an adapter's `go.mod` has
`replace github.com/bachhieu/go-micro-chassis => ../..` (adjust the depth).

## Commands

```sh
make build       # go build ./...
make test        # unit tests
make test-race   # tests with race detector (needs CGO / gcc)
make lint        # golangci-lint v2 (pinned, run via go run)
make fmt         # gofmt + goimports via golangci-lint
make vuln        # govulncheck
make examples    # go run every <package>/examples program (from repo root)
make check       # build + lint + test + examples + vuln — run before every commit
```

Go version: the two latest Go releases are supported; `go.mod` declares the
older one. CI runs on `oldstable` and `stable`.

## Rules

Architecture
- Core never imports adapters or third-party drivers. Dependency direction:
  adapters → core contracts, never the reverse.
- Core module dependency budget: fewer than 5 direct dependency families
  (current: koanf, go-playground/validator, lumberjack (log file rotation); planned: OpenTelemetry API,
  goleak). Adding a direct dependency to
  the root `go.mod` needs a justification in the PR.
- Explicit over magic: constructor injection and functional options; no
  reflection-based DI, no generic service locator (`Get[T]`), no `init()`
  side effects.
- Global state is allowed in exactly two places, each wrapping an exported
  type so tests can use their own instance:
  - an adapter's package-level client manager (`InstallClientManager` /
    `GetClient(name)`, ADR 0003);
  - the process config (`config.MustInit` once in main, then
    `config.UnmarshalKey` / `config.Get*`, ADR 0006).
- Modules read their config section with `config.UnmarshalKey(section, &cfg)`,
  preferably in `Init` so errors flow through the lifecycle.
- Modules run in registration order (Init/Start sequential, Stop reversed).
  There is no dependency graph; register infrastructure first, transport last.
- Small interfaces, defined by the consumer.
- `Module.Start` is **blocking** and signals readiness via `ready()`. Changing
  the `Module` interface or lifecycle semantics requires updating the ADR and
  the plan in the same change.

Go style
- `context.Context` is the first parameter; never store it in a struct.
- Wrap errors with `%w`; lifecycle errors are `*app.Error` (module, phase,
  code, cause) and several of them `*app.AggregateError`, not
  `errors.Join`. Panic stacks go in `Error.Stack`, never in `Error()`.
- Log with `log/slog`; never log secrets, tokens, `Authorization`/`Cookie`
  headers, or request bodies by default.
- Every goroutine has an owner and a way to stop; tests must not leak
  goroutines.
- Exported identifiers have doc comments.

Examples
- Examples live **only** in a folder `examples/` inside the package they
  demonstrate (`config/examples/`, `logger/examples/`, …), never as Go
  `Example*` functions in `_test.go` files.
- Keep them simple: a `main.go` that calls the package and logs the result,
  plus any data file it needs. No assertions or scenario frameworks.
- Run from the repo root: `go run ./config/examples`.

Tests
- Table-driven tests in the same package or `_test` package; use
  `t.Parallel()` where safe.
- Cover failure paths (rollback, timeout, panic, concurrent shutdown), not just
  the happy path.
- Integration tests that need containers use the `integration` build tag.

Language
- Code, identifiers, code comments, commit messages: **English**.
- Design docs (`docs/architecture-plan.html`, ADRs) may be Vietnamese.

## Git

- Conventional Commits: `feat:`, `fix:`, `docs:`, `test:`, `refactor:`,
  `chore:`, `ci:`. Scope optional, e.g. `feat(lifecycle): ...`.
- One logical change per commit; keep `make check` green.
- Never commit secrets, `.env` files, or credentials.
- Alway ask before commit
