# AGENTS.md

`go-micro-chassis`: lifecycle runtime for Go microservices
(`chassis.New(app, transport).Serve()`). Not a web framework. Pre-1.0 (Phases
0–7 of `docs/architecture-plan.html` done, except the service template and the
first release): the API may still break.

## Commands

- Focused test: `go test ./app -run TestX -count=1`
- Race: `make test-race`
- Full gate: `make check` (build + lint + test + examples + vuln) before every commit.
- Also: `make test`, `make lint`, `make fmt`, `make examples`.
- Integration (Docker): `make dev-up`, then `make test-integration`; `make dev-down` removes the containers.

## Go rules
- Follow Effective Go and Go Code Review Comments.
- Read the Go version from `go.mod`; do not hardcode it.
- `context.Context` first for I/O/cancellable work.
- Log through `logger.Logger`; see the Logging section of `.agents/context/go-style.md`.
- Wrap errors with `%w` and operation context; do not log-and-return.
- Do not hand-format. Do not run gofmt on `vendor/`.
- Prefer simple, direct code; add abstraction only when semantics justify it.
- Exported symbols get doc comments; comments explain non-obvious constraints.
- Tests are deterministic and network-free; add/update tests for changed behavior.
- Run `go test -race ./...` when concurrency or shared state changes.

## Scope and safety
- Never commit, push, or open a PR unless asked.
- Ask before destructive or hard-to-reverse git operations.
- Never touch secrets or gitignored files.
- Verify library APIs against pkg.go.dev or the module cache, not memory.
- Read `CONTRIBUTING.md` and any subdirectory `AGENTS.md` before editing.

## Architecture
- Handlers stay thin; I/O belongs at the boundary.
- One canonical representation per concept; no parallel ways to do the same thing.
- Validate at boundaries and fail early.
- Every module folder has the same files: `config.go`, `<module>.go`, and when
  needed `option.go`, `interface.go` (see `.agents/context/architecture.md`).

## More context
- Architecture: `.agents/context/architecture.md`
- Testing: `.agents/context/testing.md`
- Go style: `.agents/context/go-style.md`
