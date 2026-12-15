# Architecture

Design source of truth, rationale and roadmap:
[`docs/architecture-plan.html`](../../docs/architecture-plan.html). Read the
relevant section before changing lifecycle, module contracts, errors or
security. Open decisions are listed in its section 1.2 ("Quyết định còn mở");
raise them, never decide them silently in code. Decision records: `docs/adr/`.

## Modules and dependencies

- Core never imports adapters or third-party drivers. Dependency direction:
  adapters → core contracts, never the reverse.
- Adapters with external drivers (`database/*`, `messaging/*`,
  `transport/grpc`, `observability/*`, `storage/*`) each get their own
  `go.mod` and are listed in `go.work`. Until the core is tagged, an adapter's
  `go.mod` has `replace github.com/bachhieu/go-micro-chassis => ../..`
  (adjust the depth).
- Core dependency budget: fewer than 5 direct dependency families (koanf,
  go-playground/validator, lumberjack). A new one needs a justification in
  the PR.
- No empty packages: create a package only when it is implemented.
  Implementation details that are not public API yet live under `internal/`.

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
- No package-level mutable state, no `init()` side effects. Two exceptions:
  an adapter's default client manager (ADR 0003) and the process config
  (ADR 0006). Both are thin wrappers over an exported type, set once, and
  return errors (never panic) when used before initialization.
- Every exported identifier has a doc comment starting with its name.

## Config

- Each module owns a config struct with lowercase `koanf` tags and reads its
  section with `config.UnmarshalKey(section, &cfg)`, preferably in `Init`.
- Defaults are the struct's field values before `UnmarshalKey`.
- Simple rules go in `validate` tags; cross-field rules in `Validate() error`.
- Prefer `UnmarshalKey` over `Get*` for module config: it validates and reports
  unknown keys; `Get*` silently returns zero values for misspelled keys.
