package chassis

import (
	"log/slog"
	"time"
)

// Default timeouts.
const (
	// DefaultStartupTimeout is the time each module gets for Validate, for
	// Init, and for Start to call ready.
	DefaultStartupTimeout = 30 * time.Second
	// DefaultShutdownTimeout is the total time all modules get to stop. It
	// matches the default terminationGracePeriodSeconds of Kubernetes.
	DefaultShutdownTimeout = 30 * time.Second
)

// stopGrace is how long the app still waits for a module after cancelling
// its context once the shutdown deadline has passed.
const stopGrace = time.Second

// Option configures an App.
type Option func(*App)

// WithName sets the service name used in logs.
func WithName(name string) Option {
	return func(a *App) { a.name = name }
}

// WithVersion sets the service version used in logs.
func WithVersion(version string) Option {
	return func(a *App) { a.version = version }
}

// WithLogger sets the logger for lifecycle events. The default is
// slog.Default() at the time New is called.
func WithLogger(l *slog.Logger) Option {
	return func(a *App) {
		if l != nil {
			a.log = l
		}
	}
}

// WithStartupTimeout sets the time each module gets for Validate, for Init,
// and for Start to call ready. Non-positive values are ignored.
func WithStartupTimeout(d time.Duration) Option {
	return func(a *App) {
		if d > 0 {
			a.startupTimeout = d
		}
	}
}

// WithShutdownTimeout sets the total time all modules get to stop.
// Non-positive values are ignored.
func WithShutdownTimeout(d time.Duration) Option {
	return func(a *App) {
		if d > 0 {
			a.shutdownTimeout = d
		}
	}
}
