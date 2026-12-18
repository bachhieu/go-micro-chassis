# Architecture

Design source of truth, rationale and roadmap:
[`docs/architecture-plan.html`](../../docs/architecture-plan.html). Read the
relevant section before changing lifecycle, module contracts, errors or
security. Open decisions are listed in its section 1.2 ("Quyết định còn mở");
raise them, never decide them silently in code. Decision records: `docs/adr/`.

## Modules and dependencies

- Core never imports adapters or third-party drivers. Dependency direction:
  adapters → core contracts, never the reverse.
- Adapters with external drivers (`database/sqldb`, `database/redb`,
  `brokers/*`, `transport/fiber`, `transport/grpc`, `client/*`,
  `observability`, `resilience`, `logger/fluentd`, `noti/firebase`,
  `storage/*`, `auth/oidc`, `auth/login`) each get their own
  `go.mod` and are listed in `go.work`. Until the core is tagged, an adapter's
  `go.mod` has `replace github.com/bachhieu/go-micro-chassis => ../..`
  (adjust the depth).
- Core dependency budget: the direct dependency families of the root
  `go.mod` are koanf (with mapstructure), go-playground/validator, lumberjack,
  `golang.org/x/crypto`, robfig/cron, the OpenTelemetry API with otelhttp,
  and, for `chassistest` only, the OpenTelemetry SDK and goleak. A new one
  needs a justification in the PR.
- No empty packages: create a package only when it is implemented.
  Implementation details that are not public API yet live under `internal/`.

## Module folder layout

Every module (a package with its own folder, public or under `internal/`)
uses the same file names, so a reader knows where to look:

```text
app/
  config.go      configuration of the module: Config, its defaults and
                 validation, the config section name
  app.go         main code, named after the module; may hold its structs
  option.go      optional: Option and every With... function
  interface.go   optional: interfaces through which the module talks to other
                 modules, those it needs and those others implement
  test/          optional: tests that use only the exported API
```

- The main file has the name of the folder: `worker/worker.go`,
  `database/sqldb/sqldb.go`.
- Leave out a file that would be empty: no options, no `option.go`.
- `Config` and `Option` are not declared in the main file.
- Another file is allowed only for a separate responsibility that would make
  the main file hard to read, and is named after it: `migrate.go`,
  `middleware.go`.
- A module with many tests keeps them in `test/` (package `<module>_test`).
  Only tests that need unexported parts stay next to the code, in
  `<module>_test.go`: Go cannot reach them from another folder.
- Each module declares its own `Config`. A module that owns another one nests
  its `Config` instead of copying the fields: `app.Config.Lifecycle` is
  `lifecycle.Config`, section `app.lifecycle`.
- Declare a concept once. To expose a type of an internal package, use an
  alias (`type Module = lifecycle.Module`), not a second declaration.
- New modules follow this layout. Move an existing module to it when its part
  of `docs/refactor_plan.md` is done, not in an unrelated change.

## Parent and child modules

Whoever creates a module owns it: its config, its instance and its lifecycle.

- Created by `main` and registered in the app (worker, sqldb, servers): an
  independent module. It reads its own top-level config section, and `app`
  never holds its config.
- Created by another module (`app/internal/lifecycle`): a child.
  - Config: the child declares `Config`, the parent nests it as a field
    (`app.<child>` in YAML) and passes it to the child's `New`. The child never
    reads the config itself. Do not repeat its fields and convert them, unless
    the values differ.
  - Instance: a private, named field of the parent, never embedded. Create it
    as soon as its config is known: in `New`, or in `Init` when the parent
    reads its config there.
  - Lifecycle: if the child has something to start or stop, the parent does it.
  - The child never points back to the parent: it gets what it needs as
    parameters or through a small interface.

## Adapters of the same kind

Adapters that do the same job for different technologies share the sequence
and differ only in the technology.

- The shared part is one internal base. It owns what is the same for all of
  them: reading the config, lifecycle order, state, logging, error wrapping.
- Each adapter implements a small internal interface, defined by the base,
  with only the steps that differ.
- A new adapter writes its `Config`, its options and that interface, nothing
  else of the sequence.
- Extract the base once two adapters repeat the same code, not before.
- Modules with named clients use `internal/clients` (`storage/s3`,
  `auth/login`, `client/http`, `client/grpc`): it reads the section, opens, checks
  and closes the clients. The channels of
  `noti` use `noti.Manager`, which does not check the provider.
- Never hide the technology behind a common public interface: return the
  native type of its library, so no feature is lost.
- A public interface exists only where the caller treats every adapter the
  same way.

## Lifecycle

- Modules run in registration order (Init/Start sequential, Stop reversed).
  There is no dependency graph; register infrastructure first, transport last.
- `Module.Start` is blocking and signals readiness via `ready()`.
- Changing the `Module` interface or lifecycle semantics requires updating the
  ADR and the plan in the same change.

## API design

- Constructors: `New(cfg Config, opts ...Option) *T`. Functional options for
  optional settings; required inputs are parameters.
- Return concrete types, accept small interfaces defined by the consumer.
- No reflection-based DI, no generic service locator (`Get[T]`).
- No package-level mutable state, no `init()` side effects. Six exceptions:
  an adapter's default client manager (ADR 0003), the process config
  (ADR 0006), the process logger (`logger`), the App of the process
  (`app.Instance`), the error codes in use (`contract`, to refuse a code
  declared twice) and how to open a Redis store (`idempotency.RegisterRedis`,
  set by `redb.InstallClientManager`). The first two are thin
  wrappers over an exported type, set once. A client manager returns errors
  (never panics) when used before initialization; the config loads itself on the
  first read.
- Every exported identifier has a doc comment starting with its name.

## Responses and errors

- Services answer with package `contract`. It never imports a transport: each
  transport translates it (HTTP status, gRPC code), and `brokers` does not
  retry a 4xx other than 429.
- Declare errors as package variables. The caller sees the code and the
  message; the cause (`Wrap`) is only logged.

## Config

- Config structs have lowercase `koanf` tags. An independent module reads its
  section with `config.UnmarshalKey(section, &cfg)`, preferably in `Init`.
- Defaults are the struct's field values before `UnmarshalKey`.
- Simple rules go in `validate` tags; cross-field rules in `Validate() error`.
- Prefer `UnmarshalKey` over `Get*` for module config: it validates the
  section. Unknown keys are ignored in the config of the process.
