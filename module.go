package chassis

import "context"

// Module is the unit of lifecycle managed by the chassis runtime.
//
// The draft contract (see section 3.1 of the architecture plan):
//
//   - Init prepares resources and dependencies. It must not start serving.
//   - Start is blocking: it runs the module's main work until the module
//     stops. It calls ready once the module can accept work (port bound,
//     subscription established). Returning nil before calling ready means the
//     module has no background work and counts as ready.
//   - Stop stops accepting new work, drains in-flight work within the deadline
//     of ctx and releases resources. A completed drain makes Start return.
//
// Rollback semantics (which methods run after an earlier phase fails) are an
// open decision (B3) and are not yet part of this contract.
type Module interface {
	// Name returns a unique, stable module name such as "http-main".
	Name() string

	// Init prepares the module. It runs in dependency order.
	Init(ctx context.Context) error

	// Start runs the module until it stops. It must call ready exactly when
	// the module can accept work. ready is safe to call more than once and
	// from any goroutine.
	Start(ctx context.Context, ready func()) error

	// Stop gracefully stops the module within the deadline of ctx.
	Stop(ctx context.Context) error
}

// DependencyProvider is implemented by modules that depend on other modules.
// Dependencies are referenced by module name.
type DependencyProvider interface {
	DependsOn() []string
}

// Validator is implemented by modules that validate their configuration
// before Init.
type Validator interface {
	Validate(ctx context.Context) error
}

// HealthChecker is implemented by modules that report their health.
type HealthChecker interface {
	Check(ctx context.Context) error
}
