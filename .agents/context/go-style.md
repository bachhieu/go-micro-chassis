# Go style

Read `AGENTS.md` first for commands, safety rules and scope. This file covers
Go conventions that gofmt/golangci-lint do not enforce or that agents commonly
get wrong.

Authorities, in order:
1. Existing code in the touched package (match it).
2. `.golangci.yml` and CI.
3. Effective Go and Go Code Review Comments.
4. This file, for repo-specific tie-breakers.

If this file and the code disagree, stop and ask before "fixing" either.

## Formatting and imports

- Format only with `make fmt` (gofmt + goimports). Never hand-align.
- Import groups: stdlib, third-party, then `github.com/bachhieu/go-micro-chassis/...`
  (goimports `local-prefixes`). No custom groups.
- No dot imports.

## Naming

- Packages: lowercase, single word, no underscores, no `util`/`common`/`helpers`.
  Name a package by what it provides.
- Avoid stutter: `httpserver.Server`, not `httpserver.HTTPServer`.
- One-method interfaces are named after the method + `er` (`Prober`).
- Acronyms keep case: `URL`, `ID`, `HTTP`, `JSON`. Exported `HTTPClient`,
  unexported `httpClient`; never `HttpClient`, `JsonBody`.
- Receivers: one or two letters, the same on every method of a type
  (`a *App`, `s *Server`). Never `self` or `this`.

## Errors

- Return errors; do not panic in library code. Panic only for programmer
  errors caught at init/test time.
- Never `log.Fatal`, `log.Panic` or `os.Exit` outside `main`.
- Wrap with `fmt.Errorf("loading config %q: %w", path, err)`; never `%v` for
  an error you return.
- Do not log an error and return it: pick one.
- Check every returned error, including `Close()` on writers.
- Sentinel errors (`ErrDuplicateModule`, `ErrStartupTimeout`, …) are
  package-level `var`s created with `errors.New` and checked with `errors.Is`.
  Keep them unexported unless callers must match them.
- Custom error types implement `Error() string` and, when wrapping, `Unwrap()`.
- Lifecycle failures are reported as `*apperr.Error` (module, phase, `Code`,
  cause, rollback errors). Multiple failures are reported as
  `*apperr.AggregateError`, not `errors.Join`, so module and phase context is
  kept. Both unwrap, so `errors.Is` / `errors.As` reach every cause.
- Test for a kind of failure with a pattern:
  `errors.Is(err, &apperr.Error{Code: apperr.CodePanic})`.
- A recovered panic becomes `Code: CodePanic` wrapping `ErrPanic`; its stack
  is in `Error.Stack` and is logged on the server only.
- Log errors as an attribute: `log.Error(ctx, "...", "err", err)`; `*apperr.Error` logs as a
  group (module, phase, code, cause) without the stack.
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
- Respect cancellation: check `ctx.Err()` before expensive work and pass `ctx`
  to every downstream call that accepts one.
- Context values are for request-scoped metadata (request ID, trace IDs),
  never for optional parameters or dependencies.
- Shutdown uses a **new** context with its own deadline, not the cancelled run
  context.
- Each module's `Start` receives its own context; cancelling it is a hard
  abort, not the normal stop signal. Normal stop goes through `Stop(ctx)`.

## Concurrency

- Every goroutine has a clear owner and a stop path; "fire and forget" is a
  bug. Prefer `errgroup` for goroutines that share a lifetime.
- Channels are for handoff, not for state. Never close a channel from the
  receiver; never send on a closed channel.
- `sync.Mutex` protects fields: say which fields it guards in a comment above
  them.
- Recover panics at goroutine boundaries owned by the chassis and convert them
  to errors with the stack logged.
- Every goroutine a module starts begins with `defer app.Recover(&err)`
  or is wrapped with `app.Safe(fn)` (e.g. `g.Go(app.Safe(fn))`), and
  its error is returned from `Start`. An unrecovered panic in any goroutine
  kills the whole process.
- Protect state transitions with a mutex or atomics. Every new `go` statement
  or shared-state change needs `make test-race` before claiming done.

## Types and APIs

- Make the zero value usable. If it cannot be, say so in the type's doc
  comment and provide a constructor.
- Return `(T, error)`, not `(T, bool)`, when the failure has a reason. Return
  `*T` only when `nil` means something or the type must not be copied.
- Exported struct fields are part of the API; adding one is a change,
  reordering breaks literal init.
- Do not embed types to "inherit" methods; embed only when the embedded type
  is meant to be part of the public API.
- Interfaces stay small (1–3 methods) and are defined by the consumer. Do not
  create one until there are two implementations or a real boundary to fake;
  "for testability" alone is not enough.
- Keep comments few. A function that reads clearly from its name, signature
  and body gets no comment when unexported, and a one-line doc comment
  starting with its name when exported (`revive` requires one).
- Write more only for what the code cannot show: why, a constraint, ownership,
  concurrency, or a contract the caller must follow. Never restate the code,
  inside a function body either; prefer a better name to a comment.
- Generics only for container/algorithm shapes. One instantiation in the repo
  means write the concrete type. Use the narrowest constraint that works.

## Slices, maps, strings

- A `nil` slice is valid; do not normalize it to `[]T{}` unless a JSON
  contract requires `[]`.
- Preallocate when the size is known: `make([]T, 0, n)`.
- `strings.Builder` for concatenation in loops; `fmt.Sprintf` only when the
  formatting verbs justify the allocation.

## Logging

- The process has one logger. Call the package functions:
  `logger.Debug/Info/Warn/Error(ctx, msg, args...)`, or `logger.With(args...)`
  for fixed attributes. Do not add a `WithLogger` option, a logger
  parameter or a `log` field.
- `app.Instance` adds `service`, `version`, `env` and `instance` to every record
  of the process: do not log other values under these keys.
- Another backend is a `slog.Handler` installed with `logger.SetDefault`.
- A test that reads the logs calls `logger.SetDefault` and is not parallel.
- Never call `slog` directly, except in `config`, which runs before the
  logger exists and cannot import it. Third-party libraries that log with
  `slog` still reach the same handler.
- Always pass the request/operation `ctx`, so attributes added with
  `logger.WithAttrs` (request_id, …) are logged.
- Log attributes, not interpolated strings: `log.Info(ctx, "started", "addr", addr)`,
  never `log.Info(ctx, fmt.Sprintf("started %s", addr))`.
- One log per event, at the layer with the most context.
- Standard fields: `service`, `version`, `env`, `instance`, `request_id`,
  `trace_id` and `span_id` are added for you. Log `module` (the name of the
  module: server, consumer, pool, ...), `err` (an error) and `duration` (how
  long something took) under these names only.
- Never log: passwords, tokens, API keys, `Authorization`, `Cookie`,
  `Set-Cookie`, request/response bodies (unless explicitly enabled with
  redaction).
- Guard expensive log arguments with `log.Enabled(ctx, level)` in hot paths.

## Metrics

- Follow [`docs/metrics.md`](../../docs/metrics.md): labels only take a
  small set of values known in advance (never IDs, raw paths, SQL, error
  messages); detail goes to spans and logs.
- Instruments come from an injectable `metric.MeterProvider`
  (`WithMeterProvider`, default `otel.GetMeterProvider()`); list each
  metric with its labels, as Prometheus names it, in that option's doc
  comment.

## Examples

- Examples live in `<package>/examples/` as a small `package main` program,
  never as `Example*` functions in `_test.go` files.
- Keep them simple: call the package and log the result. Correctness is
  covered by tests, not examples.
- Paths in examples are relative to the repo root; run them with
  `go run ./<package>/examples`. `make examples` runs them all and CI checks
  they still build and run.

## Language

- Code, identifiers, code comments, commit messages: English.
- Design docs (`docs/architecture-plan.html`, ADRs) may be Vietnamese.

## Things agents get wrong — check before finishing

- Adding an interface, builder or config struct the task did not ask for.
- Renaming exported identifiers, fields or methods as a drive-by cleanup.
- Changing a signature used by other packages to make a test pass.
- Adding `context.Background()` inside request-scoped code to dodge a
  cancellation issue.
- Deleting a "flaky" test instead of finding the race.
- Adding a third-party dependency for something the stdlib does. Ask first.

## When unsure

Match the surrounding file. If it is inconsistent, ask before picking a side.
Do not refactor "while here".
