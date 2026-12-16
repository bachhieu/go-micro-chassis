package lifecycle

import "context"

// Module is the unit of lifecycle. app.Module documents the contract.
type Module interface {
	// Category returns what kind of module it is, such as "database". The
	// banner groups the modules by category.
	Category() string

	// Name returns a unique, stable module name such as "http-main".
	Name() string

	// Validate checks the config of the module. It runs for every module
	// before the first Init. Return nil if there is nothing to check.
	Validate(ctx context.Context) error

	// Init prepares the module. It runs in registration order.
	Init(ctx context.Context) error

	// Start runs the module until it stops. It must call ready exactly when
	// the module can accept work. ready is safe to call more than once and
	// from any goroutine.
	Start(ctx context.Context, ready func()) error

	// Check returns why the module is unhealthy, or nil. The readiness probe
	// calls it while the app runs.
	Check(ctx context.Context) error

	// Stop gracefully stops the module within the deadline of ctx.
	Stop(ctx context.Context) error
}
