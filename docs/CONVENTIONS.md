# Coding conventions

These conventions apply to all packages in this repository. Rationale and
background are in [architecture-plan.html](architecture-plan.html).

## Errors

- Wrap with `fmt.Errorf("...: %w", err)`; never `%v` for an error you return.
- Sentinel errors (`ErrDuplicateModule`, `ErrMissingDependency`, …) are
  package-level `var`s created with `errors.New` and checked with `errors.Is`.
- Lifecycle failures are reported as `*ChassisError` (module, phase, code,
  cause). Multiple failures are reported as `*AggregateError`, not
  `errors.Join`, so module and phase context is kept.
- Error messages are lowercase, without trailing punctuation, and never
  contain secrets, SQL, file paths or stack traces. Stack traces are logged,
  not embedded in `Error()`.
- Errors returned to external clients are sanitized: code + generic message +
  request ID.

## Context

- `ctx context.Context` is the first parameter of any function that blocks,
  does I/O, or may be cancelled.
- Never store a context in a struct. Never pass `nil`; use
  `context.Background()` only at entry points and in tests.
- Shutdown uses a **new** context with its own deadline, not the cancelled run
  context.
- Each module's `Start` receives its own context; cancelling it is a hard
  abort, not the normal stop signal. Normal stop goes through `Stop(ctx)`.

## Logging

- Use `*slog.Logger` directly; no wrapper unless it adds real behavior.
- Standard fields: `service`, `version`, `environment`, `module`, `phase`,
  `request_id`, `trace_id`, `span_id`.
- Never log: passwords, tokens, API keys, `Authorization`, `Cookie`,
  `Set-Cookie`, request/response bodies (unless explicitly enabled with
  redaction).
- Guard expensive log arguments with `logger.Enabled(ctx, level)` in hot paths.

## Concurrency

- Every goroutine has a clear owner and a stop path. Prefer `errgroup` for
  groups of goroutines that share a lifetime.
- Recover panics at goroutine boundaries owned by the chassis and convert them
  to errors with the stack logged.
- Protect state transitions with a mutex or atomics; run tests with `-race`.

## API design

- Constructors: `New(cfg Config, opts ...Option) *T`. Functional options for
  optional settings; required inputs are parameters.
- Return concrete types, accept small interfaces.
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

## Examples

- Examples live in `<package>/examples/` as a small `package main` program,
  never as `Example*` functions in `_test.go` files.
- Keep them simple: call the package and log the result. Correctness is
  covered by tests, not examples.
- Paths in examples are relative to the repo root; run them with
  `go run ./<package>/examples`. `make examples` runs them all and CI checks
  they still build and run.

## Testing

- Table-driven tests with `t.Run`; `t.Parallel()` where safe.
- Test failure paths: rollback, timeout, panic, cancellation, concurrent
  shutdown.
- No goroutine leaks: tests use `goleak` once `chassistest` exists.
- Time-dependent code takes a clock; tests use a fake clock, not `time.Sleep`.
- Integration tests needing containers use `//go:build integration`.
- Benchmarks for hot paths use `b.ReportAllocs()`.
