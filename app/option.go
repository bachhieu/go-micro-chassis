package app

import "time"

// Option configures an App. Options win over the config file.
type Option func(*Config)

// WithName sets the service name.
func WithName(name string) Option {
	return func(c *Config) { c.Name = name }
}

// WithVersion sets the service version.
func WithVersion(version string) Option {
	return func(c *Config) { c.Version = version }
}

// WithStartupTimeout sets the time each module gets for Validate, for Init,
// and for Start to call ready. Non-positive values are ignored.
func WithStartupTimeout(d time.Duration) Option {
	return func(c *Config) {
		if d > 0 {
			c.Lifecycle.StartupTimeout = d
		}
	}
}

// WithTotalStartupTimeout limits the whole startup, from Run to every
// module ready. When it passes, the module being started fails with
// ErrStartupTimeout (even an optional one) and the app rolls back.
// Non-positive values mean no limit, the default.
func WithTotalStartupTimeout(d time.Duration) Option {
	return func(c *Config) {
		if d > 0 {
			c.Lifecycle.TotalStartupTimeout = d
		}
	}
}

// WithShutdownTimeout sets the total time of a shutdown: the drain delay, then
// all modules stopping. Non-positive values are ignored.
func WithShutdownTimeout(d time.Duration) Option {
	return func(c *Config) {
		if d > 0 {
			c.Lifecycle.ShutdownTimeout = d
		}
	}
}

// WithDrainDelay sets how long the app still serves, not ready, once asked to
// stop, so that load balancers stop sending requests first. It must be shorter
// than the shutdown timeout. 0 stops at once, which suits tests; negative values
// are ignored.
func WithDrainDelay(d time.Duration) Option {
	return func(c *Config) {
		if d >= 0 {
			c.Lifecycle.DrainDelay = d
		}
	}
}

// WithOptionalRetry sets the backoff of the Init retries of optional
// modules: wait initial, then double the wait after each failure, up to
// max. Non-positive values keep those of the config (1s, 30s by default).
func WithOptionalRetry(initial, maxWait time.Duration) Option {
	return func(c *Config) {
		c.Lifecycle.OptionalRetry.Enabled = true
		if initial > 0 {
			c.Lifecycle.OptionalRetry.Initial = initial
		}
		if maxWait > 0 {
			c.Lifecycle.OptionalRetry.Max = maxWait
		}
	}
}

// WithoutOptionalRetry leaves an optional module whose Init failed degraded
// until the process restarts.
func WithoutOptionalRetry() Option {
	return func(c *Config) { c.Lifecycle.OptionalRetry.Enabled = false }
}

// WithHealthTimeout sets how long each module health check may take.
// Non-positive values are ignored.
func WithHealthTimeout(d time.Duration) Option {
	return func(c *Config) {
		if d > 0 {
			c.Lifecycle.HealthTimeout = d
		}
	}
}

// WithHealthCacheTTL sets how long health results are reused. 0 disables
// the cache; negative values are ignored.
func WithHealthCacheTTL(d time.Duration) Option {
	return func(c *Config) {
		if d >= 0 {
			c.Lifecycle.HealthCacheTTL = d
		}
	}
}
