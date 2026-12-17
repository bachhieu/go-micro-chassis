package lifecycle

import (
	"time"

	"github.com/bachhieu/go-micro-chassis/app/health"
)

// Config is the "app.lifecycle" config section: how the modules are run.
type Config struct {
	// StartupTimeout is the time each module gets for Validate, for Init and
	// for Start to call ready.
	StartupTimeout time.Duration `koanf:"startup_timeout" validate:"gt=0"`
	// TotalStartupTimeout limits the whole startup; 0 means no limit.
	TotalStartupTimeout time.Duration `koanf:"total_startup_timeout" validate:"gte=0"`
	// ShutdownTimeout is the total time of a shutdown: DrainDelay, then all
	// modules stopping.
	ShutdownTimeout time.Duration `koanf:"shutdown_timeout" validate:"gt=0"`
	// DrainDelay is how long the app still serves, not ready, once asked to stop:
	// load balancers need that time to stop sending requests (ADR 0012). It must
	// be shorter than ShutdownTimeout; 0 stops at once.
	DrainDelay time.Duration `koanf:"drain_delay" validate:"gte=0"`
	// HealthTimeout is the time each module health check may take.
	HealthTimeout time.Duration `koanf:"health_timeout" validate:"gt=0"`
	// HealthCacheTTL is how long health results are reused; 0 disables the
	// cache.
	HealthCacheTTL time.Duration `koanf:"health_cache_ttl" validate:"gte=0"`
	OptionalRetry  Retry         `koanf:"optional_retry"`
}

// Retry says how an optional module whose Init failed is retried while the
// app runs.
type Retry struct {
	Enabled bool `koanf:"enabled"`
	// Initial is the first wait, doubled after each failure up to Max.
	Initial time.Duration `koanf:"initial" validate:"gt=0"`
	Max     time.Duration `koanf:"max" validate:"gt=0"`
}

// DefaultConfig returns the config of an app that sets nothing.
func DefaultConfig() Config {
	return Config{
		StartupTimeout:  30 * time.Second,
		ShutdownTimeout: 25 * time.Second, // below the 30s Kubernetes gives a pod
		DrainDelay:      5 * time.Second,
		HealthTimeout:   health.DefaultTimeout,
		HealthCacheTTL:  health.DefaultCacheTTL,
		OptionalRetry:   Retry{Enabled: true, Initial: time.Second, Max: 30 * time.Second},
	}
}
