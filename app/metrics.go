package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/bachhieu/go-micro-chassis/app/apperr"
	"github.com/bachhieu/go-micro-chassis/app/buildinfo"
	"github.com/bachhieu/go-micro-chassis/app/health"
)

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
	return func(a *App) {
		if mp != nil {
			a.meterProvider = mp
		}
	}
}

// moduleState is the lifecycle state of one module, reported by the
// chassis.module.state metric.
type moduleState string

const (
	moduleCreated     moduleState = "created"
	moduleInitialized moduleState = "initialized"
	moduleRunning     moduleState = "running"
	moduleStopping    moduleState = "stopping"
	moduleStopped     moduleState = "stopped"
	moduleFailed      moduleState = "failed"
)

var moduleStates = []moduleState{moduleCreated, moduleInitialized, moduleRunning, moduleStopping, moduleStopped, moduleFailed}

// transition is one module state change, the key of the transition counts.
type transition struct {
	module   string
	from, to moduleState
}

// setModuleState moves r to state to and counts the transition.
func (a *App) setModuleState(r *moduleRun, to moduleState) {
	a.mu.Lock()
	defer a.mu.Unlock()
	from := r.state
	if from == to {
		return
	}
	r.state = to
	if a.transitions == nil {
		a.transitions = make(map[transition]int64)
	}
	a.transitions[transition{module: r.name, from: from, to: to}]++
}

// countRegistrationError counts a failed Register call by reason.
func (a *App) countRegistrationError(err error) {
	reason := "invalid"
	switch {
	case errors.Is(err, apperr.ErrDuplicateModule):
		reason = "duplicate"
	case errors.Is(err, apperr.ErrRegistrationClosed):
		reason = "after_run"
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.regErrors == nil {
		a.regErrors = make(map[string]int64)
	}
	a.regErrors[reason]++
}

// appMetrics holds the synchronous instruments recorded while the app runs.
type appMetrics struct {
	shutdown metric.Float64Histogram
	health   metric.Int64Gauge
}

// recordShutdown records how long Stop of a module took.
func (m *appMetrics) recordShutdown(ctx context.Context, module string, took time.Duration) {
	if m != nil {
		m.shutdown.Record(ctx, took.Seconds(), metric.WithAttributes(attribute.String("module", module)))
	}
}

// recordHealth sets the health check status gauge from a health report.
func (m *appMetrics) recordHealth(ctx context.Context, results []health.Result) {
	if m == nil {
		return
	}
	for _, r := range results {
		var v int64
		if r.Status == health.StatusHealthy {
			v = 1
		}
		m.health.Record(ctx, v, metric.WithAttributes(attribute.String("check", r.Name), attribute.Bool("optional", r.Optional)))
	}
}

// durationBuckets are the histogram bounds of the startup and shutdown
// durations, in seconds: module startup ranges from microseconds to the
// startup timeout.
var durationBuckets = []float64{0.001, 0.005, 0.01, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}

// registerMetrics reports the module states while runs exist and records
// the startup duration of the running modules. The returned function
// unregisters the callback.
func (a *App) registerMetrics(ctx context.Context, runs []*moduleRun) (unregister func(), err error) {
	mp := a.meterProvider
	if mp == nil {
		mp = otel.GetMeterProvider()
	}
	meter := mp.Meter(MeterName)
	wrap := func(err error) error { return fmt.Errorf("chassis: metric: %w", err) }

	up, err := meter.Int64ObservableGauge("chassis.module.up",
		metric.WithDescription("1 while the module runs, else 0."))
	if err != nil {
		return nil, wrap(err)
	}
	state, err := meter.Int64ObservableGauge("chassis.module.state",
		metric.WithDescription("1 for the current lifecycle state of the module, else 0."))
	if err != nil {
		return nil, wrap(err)
	}
	transitions, err := meter.Int64ObservableCounter("chassis.lifecycle.transitions",
		metric.WithDescription("Module lifecycle state changes."))
	if err != nil {
		return nil, wrap(err)
	}
	degraded, err := meter.Int64ObservableGauge("chassis.degraded.modules",
		metric.WithDescription("Number of optional modules that have failed."))
	if err != nil {
		return nil, wrap(err)
	}
	regErrors, err := meter.Int64ObservableCounter("chassis.registration.errors",
		metric.WithDescription("Failed Register calls."))
	if err != nil {
		return nil, wrap(err)
	}
	version, err := meter.Int64ObservableGauge("chassis.version",
		metric.WithDescription("Always 1; the version attribute is the chassis module version."))
	if err != nil {
		return nil, wrap(err)
	}
	startup, err := meter.Float64Histogram("chassis.startup.duration", metric.WithUnit("s"),
		metric.WithDescription("Time from Validate to ready, per module."),
		metric.WithExplicitBucketBoundaries(durationBuckets...))
	if err != nil {
		return nil, wrap(err)
	}
	shutdown, err := meter.Float64Histogram("chassis.shutdown.duration", metric.WithUnit("s"),
		metric.WithDescription("Time Stop took, per module."),
		metric.WithExplicitBucketBoundaries(durationBuckets...))
	if err != nil {
		return nil, wrap(err)
	}
	healthStatus, err := meter.Int64Gauge("chassis.health.check.status",
		metric.WithDescription("1 when the health check passed the last time it ran, else 0."))
	if err != nil {
		return nil, wrap(err)
	}

	criticality := make([]attribute.KeyValue, len(runs))
	for i, r := range runs {
		criticality[i] = attribute.String("criticality", "required")
		if r.optional {
			criticality[i] = attribute.String("criticality", "optional")
		}
	}
	chassisVersion := buildinfo.Read().Chassis
	if chassisVersion == "" {
		chassisVersion = "unknown"
	}
	versionAttr := metric.WithAttributes(attribute.String("version", chassisVersion))

	reg, err := meter.RegisterCallback(func(_ context.Context, o metric.Observer) error {
		running := a.State() == StateRunning
		failed := a.Degraded()
		a.mu.Lock()
		states := make([]moduleState, len(runs))
		for i, r := range runs {
			states[i] = r.state
		}
		counts := make(map[transition]int64, len(a.transitions))
		for k, v := range a.transitions {
			counts[k] = v
		}
		regCounts := make(map[string]int64, len(a.regErrors))
		for k, v := range a.regErrors {
			regCounts[k] = v
		}
		a.mu.Unlock()

		for i, r := range runs {
			var v int64
			if running && !slices.Contains(failed, r.name) {
				v = 1
			}
			module := attribute.String("module", r.name)
			o.ObserveInt64(up, v, metric.WithAttributes(module, criticality[i]))
			for _, s := range moduleStates {
				var on int64
				if states[i] == s {
					on = 1
				}
				o.ObserveInt64(state, on, metric.WithAttributes(module, criticality[i], attribute.String("state", string(s))))
			}
		}
		for k, v := range counts {
			o.ObserveInt64(transitions, v, metric.WithAttributes(
				attribute.String("module", k.module), attribute.String("from", string(k.from)), attribute.String("to", string(k.to))))
		}
		for reason, v := range regCounts {
			o.ObserveInt64(regErrors, v, metric.WithAttributes(attribute.String("reason", reason)))
		}
		o.ObserveInt64(degraded, int64(len(failed)))
		o.ObserveInt64(version, 1, versionAttr)
		return nil
	}, up, state, transitions, degraded, regErrors, version)
	if err != nil {
		return nil, wrap(err)
	}

	for _, r := range runs {
		if r.state == moduleRunning {
			startup.Record(ctx, r.startupTook.Seconds(), metric.WithAttributes(attribute.String("module", r.name)))
		}
	}
	a.mu.Lock()
	a.metrics = &appMetrics{shutdown: shutdown, health: healthStatus}
	a.mu.Unlock()

	return func() {
		_ = reg.Unregister()
		a.mu.Lock()
		a.metrics = nil
		a.mu.Unlock()
	}, nil
}
