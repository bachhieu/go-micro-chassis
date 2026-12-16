package lifecycle

import "context"

// Module is the unit of lifecycle. app.Module documents the contract.
type Module interface {
	// Category returns what kind of module it is, such as "database". The
	// banner groups the modules by category.
	Category() string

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

// Listener is implemented by modules that listen on a network address, such
// as servers. After Init, Start compares the addresses of all modules and
// fails startup when two of them would bind the same port, before any
// module starts.
type Listener interface {
	// ListenAddr returns the configured address, such as ":8080" or
	// "127.0.0.1:9090", once Init has read the config. "" or port 0 means
	// no fixed address and is not checked.
	ListenAddr() string
}
