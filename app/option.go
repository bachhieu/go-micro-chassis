package app

import (
	"time"

	"go.opentelemetry.io/otel/metric"

	"github.com/bachhieu/go-micro-chassis/app/internal/lifecycle"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// Option configures an App. The "app.lifecycle" config section wins over the
// options that set timeouts, health checks and retries.
type Option func(*options)

// options is what New builds an App from.
type options struct {
	config        Config
	log           logger.Logger
	meterProvider metric.MeterProvider
	unmarshal     func(section string, out any) error
}

func newOptions(opts []Option) *options {
	o := &options{
		config:    Config{Lifecycle: lifecycle.DefaultConfig()},
		log:       logger.Default(),
		unmarshal: config.UnmarshalKey,
	}
	for _, opt := range opts {
		opt(o)
	}
	return o
}

// WithName sets the service name. It wins over the name in config (see
// Config).
func WithName(name string) Option {
	return func(o *options) { o.config.Name = name }
}

// WithVersion sets the service version. It wins over the version in config
// (see Config).
func WithVersion(version string) Option {
	return func(o *options) { o.config.Version = version }
}

// WithLogger sets the logger for lifecycle events. The default is
// logger.Default(), which writes with slog.Default(). Wrap a *slog.Logger
// with logger.FromSlog.
func WithLogger(l logger.Logger) Option {
	return func(o *options) {
		if l != nil {
			o.log = l
		}
	}
}

// WithStartupTimeout sets the time each module gets for Validate, for Init,
// and for Start to call ready. Non-positive values are ignored.
func WithStartupTimeout(d time.Duration) Option {
	return func(o *options) {
		if d > 0 {
			o.config.Lifecycle.StartupTimeout = d
		}
	}
}

// WithTotalStartupTimeout limits the whole startup, from Run to every
// module ready. When it passes, the module being started fails with
// ErrStartupTimeout (even an optional one) and the app rolls back.
// Non-positive values mean no limit, the default.
func WithTotalStartupTimeout(d time.Duration) Option {
	return func(o *options) {
		if d > 0 {
			o.config.Lifecycle.TotalStartupTimeout = d
		}
	}
}

// WithShutdownTimeout sets the total time all modules get to stop.
// Non-positive values are ignored.
func WithShutdownTimeout(d time.Duration) Option {
	return func(o *options) {
		if d > 0 {
			o.config.Lifecycle.ShutdownTimeout = d
		}
	}
}

// WithOptionalRetry sets the backoff of the Init retries of optional
// modules: wait initial, then double the wait after each failure, up to
// max. Non-positive values keep the defaults (1s, 30s).
func WithOptionalRetry(initial, maxWait time.Duration) Option {
	return func(o *options) {
		o.config.Lifecycle.OptionalRetry.Enabled = true
		if initial > 0 {
			o.config.Lifecycle.OptionalRetry.Initial = initial
		}
		if maxWait > 0 {
			o.config.Lifecycle.OptionalRetry.Max = maxWait
		}
	}
}

// WithoutOptionalRetry leaves an optional module whose Init failed degraded
// until the process restarts.
func WithoutOptionalRetry() Option {
	return func(o *options) { o.config.Lifecycle.OptionalRetry.Enabled = false }
}

// WithHealthTimeout sets how long each module health check may take.
// Non-positive values are ignored.
func WithHealthTimeout(d time.Duration) Option {
	return func(o *options) {
		if d > 0 {
			o.config.Lifecycle.HealthTimeout = d
		}
	}
}

// WithHealthCacheTTL sets how long health results are reused. 0 disables
// the cache; negative values are ignored.
func WithHealthCacheTTL(d time.Duration) Option {
	return func(o *options) {
		if d >= 0 {
			o.config.Lifecycle.HealthCacheTTL = d
		}
	}
}

// MeterName is the instrumentation scope of the app metrics.
const MeterName = "github.com/bachhieu/go-micro-chassis/app"

// WithMeterProvider sets where the app metrics go. The default is the
// global provider (otel.GetMeterProvider), a no-op until an SDK, such as the
// observability module, installs one.
//
// The metrics are reported from the moment every module is ready until Run
// returns. Counts and durations of the startup are kept until then, so
// nothing is lost when a module (observability) installs the SDK in Init.
// As named by the Prometheus exporter:
//
//	chassis_module_up{module, criticality}             1 while the module runs, else 0
//	chassis_module_state{module, criticality, state}   1 for the current state, else 0
//	chassis_lifecycle_transitions_total{module, from, to}
//	chassis_startup_duration_seconds{module}           Validate + Init + Start until ready
//	chassis_shutdown_duration_seconds{module}          Stop
//	chassis_degraded_modules                           number of failed optional modules
//	chassis_registration_errors_total{reason}          duplicate, after_run, invalid
//	chassis_health_check_status{check, optional}       1 healthy, else 0; set when Health runs
//	chassis_version{version}                           1; the chassis module version
//
// Module states: created, initialized, running, stopping, stopped, failed.
func WithMeterProvider(mp metric.MeterProvider) Option {
	return func(o *options) {
		if mp != nil {
			o.meterProvider = mp
		}
	}
}
