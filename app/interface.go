package app

import (
	"context"

	"github.com/bachhieu/go-micro-chassis/app/health"
	"github.com/bachhieu/go-micro-chassis/app/internal/lifecycle"
)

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
//
// Its methods are:
//
//	Category() string
//	Name() string
//	Init(ctx context.Context) error
//	Start(ctx context.Context, ready func()) error
//	Stop(ctx context.Context) error
type Module = lifecycle.Module

// Optional interfaces of a Module.
type (
	// Validator validates the config of the module before Init:
	// Validate(ctx context.Context) error.
	Validator = lifecycle.Validator
	// HealthChecker reports the health of the module:
	// Check(ctx context.Context) error.
	HealthChecker = lifecycle.HealthChecker
	// Listener is a module that listens on a network address, such as a
	// server: ListenAddr() string. Startup fails when two modules would
	// listen on the same port.
	Listener = lifecycle.Listener
)

// Application is the lifecycle API of an App. Code that drives an app, such
// as chassis.Service, depends on this interface so tests can pass a fake.
type Application interface {
	// Register adds required modules, in order.
	Register(modules ...Module) error
	// RegisterOptional adds optional modules, in order.
	RegisterOptional(modules ...Module) error
	// Run starts every module and blocks until the app has stopped.
	Run(ctx context.Context) error
	// Shutdown asks a running app to stop and waits until it has stopped.
	Shutdown(ctx context.Context) error
	// Config returns the app config of this service instance.
	Config() Config
	// State returns the current lifecycle state.
	State() lifecycle.State
	// Ready reports whether the app takes traffic (readiness probe).
	Ready() bool
	// Live reports whether the app is alive (liveness probe).
	Live() bool
	// Started reports whether startup has finished (startup probe).
	Started() bool
	// Health returns the aggregated health of the modules.
	Health(ctx context.Context) health.Report
	// Running is closed once every module is ready.
	Running() <-chan struct{}
	// Done is closed when Run has returned.
	Done() <-chan struct{}
}
