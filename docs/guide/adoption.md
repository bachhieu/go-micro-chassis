# Adoption

How to move an existing service to the chassis. Each stage can be released on
its own, and the service works after each one.

| Stage | Change | You get |
| --- | --- | --- |
| 1 | Logger and config | redacted structured logs, one config file, secret references |
| 2 | `main` becomes app and modules | ordered start and stop, rollback, signals |
| 3 | HTTP server and probes | graceful drain, request IDs, access log, readiness |
| 4 | Databases and brokers through the adapters | pool metrics, traces, health |
| 5 | Delete the old code, add `chassistest` | leak and shutdown tests |

## Stage 2: wrap what you have

Any component with a start and a stop can be a module. This one wraps a
server that blocks in `Run` and is stopped by `Close`:

```go
package legacy

import (
	"context"

	"github.com/bachhieu/go-micro-chassis/app"
)

// Server is the component that exists already.
type Server interface {
	Open() error
	Run() error // blocks until Close
	Close() error
}

// Module runs a Server in the app.
type Module struct{ srv Server }

var _ app.Module = (*Module)(nil)

// NewModule wraps srv.
func NewModule(srv Server) *Module { return &Module{srv: srv} }

// Name implements app.Module.
func (*Module) Name() string { return "legacy" }

// Category implements app.Module.
func (*Module) Category() string { return "server" }

// Validate implements app.Module.
func (*Module) Validate(context.Context) error { return nil }

// Init implements app.Module.
func (m *Module) Init(context.Context) error { return m.srv.Open() }

// Start implements app.Module.
func (m *Module) Start(_ context.Context, ready func()) error {
	ready()
	return m.srv.Run()
}

// Stop implements app.Module.
func (m *Module) Stop(context.Context) error { return m.srv.Close() }

// Check implements app.Module.
func (*Module) Check(context.Context) error { return nil }
```

Run `chassistest.RunModuleContract` on it: the most common fault of old
components is a `Close` that fails or panics the second time, or without `Run`.

## Keep what you need

- An existing router: `httpserver.New` takes any `http.Handler`.
- An existing `*sql.DB` or Redis client: keep it, and close it in a module.
  `sqldb` and `redb` return the native clients, so queries do not change.
- An existing response format: handlers written as `http.HandlerFunc` are not
  touched. Only `httpserver.HandlerFunc` uses `contract`.
- Another logger: the app logs with `log/slog`.

## Go back

Every stage is a change of `main` and of wiring, so reverting the commit is
enough. Do not change the database schema in the same release as a stage.

## Is it done?

- [ ] The old signal handling and the old `os.Exit` calls are gone.
- [ ] `go run .` then Ctrl+C exits with 0.
- [ ] A request in flight at SIGTERM is answered.
- [ ] Readiness fails when the database is down; liveness does not.
- [ ] No secret in the config file or in the logs.
- [ ] Dashboards and alerts use the new metric names.
