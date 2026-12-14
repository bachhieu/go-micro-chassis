package module

import "context"

// Module is the unit of lifecycle managed by App.
//
// Contract:
//
//   - Init prepares resources and dependencies. It must not start serving.
//     If Init fails it releases what it acquired itself: Stop is not called
//     for a module whose Init failed.
//   - Start is blocking: it runs the module's main work until the module
//     stops. It calls ready once the module can accept work (port bound,
//     subscription established). Returning nil before calling ready means the
//     module has no background work and counts as ready.
//   - Stop stops accepting new work, drains in-flight work within the deadline
//     of ctx and releases resources. A completed drain makes Start return.
//   - Stop is called for every module whose Init succeeded, also when Start
//     was never called (startup failed or was interrupted). Stop must
//     therefore handle the "initialized but not started" state and be safe to
//     call when Start already returned.
//   - The ctx given to Start is cancelled only to abort the module hard
//     (startup timeout, interrupted startup, shutdown deadline passed). A
//     normal stop always goes through Stop.
//   - Goroutines a module starts inside Start are owned by the module: it
//     waits for them and returns their errors from Start (e.g. with
//     errgroup). App recovers panics only in Validate, Init, Start and Stop;
//     a panic in another goroutine kills the process, so every such goroutine
//     is guarded with Recover or Safe.
//
// Modules are validated, initialized and started sequentially in
// registration order and stopped in reverse order. There is no dependency
// graph.
type Module interface {
	// Name returns a unique, stable module name such as "http-main".
	Name() string

	// Init prepares the module. It runs in registration order.
	Init(ctx context.Context) error

	// Start runs the module until it stops. It must call ready exactly when
	// the module can accept work. ready is safe to call more than once and
	// from any goroutine.
	Start(ctx context.Context, ready func()) error

	// Stop gracefully stops the module within the deadline of ctx.
	Stop(ctx context.Context) error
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
