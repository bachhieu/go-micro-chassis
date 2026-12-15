package app

import (
	"time"

	"github.com/bachhieu/go-micro-chassis/logger"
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

// WithName sets the service name. It wins over the name in config (see
// Config).
func WithName(name string) Option {
	return func(a *App) { a.cfg.Name = name }
}

// WithVersion sets the service version. It wins over the version in config
// (see Config).
func WithVersion(version string) Option {
	return func(a *App) { a.cfg.Version = version }
}

// WithLogger sets the logger for lifecycle events. The default is
// logger.Default(), which writes with slog.Default(). Wrap a *slog.Logger
// with logger.FromSlog.
func WithLogger(l logger.Logger) Option {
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

// WithTotalStartupTimeout limits the whole startup, from Run to every
// module ready. When it passes, the module being started fails with
// ErrStartupTimeout (even an optional one) and the app rolls back.
// Non-positive values mean no limit, the default.
func WithTotalStartupTimeout(d time.Duration) Option {
	return func(a *App) {
		if d > 0 {
			a.totalStartup = d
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

// WithBanner turns the start-up banner on or off. By default it is printed
// to stdout once every module is ready, only when stdout is a terminal.
func WithBanner(on bool) Option {
	return func(a *App) { a.banner.Enabled = &on }
}
