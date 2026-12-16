// Package metrics reports the chassis.* metrics of an app: the state of its
// modules, the lifecycle durations and the health checks. The app describes
// its modules with a Snapshot, so this package knows nothing of how they run.
// The metrics and their labels are documented on MeterName.
package metrics

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/bachhieu/go-micro-chassis/app/apperr"
	"github.com/bachhieu/go-micro-chassis/app/buildinfo"
	"github.com/bachhieu/go-micro-chassis/app/health"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// MeterName is the instrumentation scope of the app metrics. They go to the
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
const MeterName = "github.com/bachhieu/go-micro-chassis/app"

// Snapshot is the state of the app when the metrics are collected.
type Snapshot struct {
	Modules  []Module
	Degraded int // optional modules that have failed
}

// Module is the state of one module.
type Module struct {
	Name     string
	Category string // not a metric label
	Optional bool
	Up       bool
	State    string
}

// transition is a state change of a module.
type transition struct {
	module, from, to string
}

// durationBuckets are the histogram bounds of the startup and shutdown
// durations, in seconds: module startup ranges from microseconds to the
// startup timeout.
var durationBuckets = []float64{0.001, 0.005, 0.01, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}

// Metrics reports the metrics of one app, between Start and Stop. What
// happens during startup is kept and reported by Start, so nothing is lost
// when a module installs the SDK in its Init; Stop durations and health
// results recorded outside Start and Stop are dropped.
type Metrics struct {
	mu          sync.Mutex
	transitions map[transition]int64
	regErrors   map[string]int64         // by reason
	startups    map[string]time.Duration // by module, until Start
	inst        *instruments             // nil outside Start and Stop
}

// instruments exist while the metrics are reported.
type instruments struct {
	reg metric.Registration

	// Observed at each collection.
	up, state, degraded, version metric.Int64ObservableGauge
	transitions, regErrors       metric.Int64ObservableCounter

	// Recorded when the event happens.
	startup, shutdown metric.Float64Histogram
	health            metric.Int64Gauge
}

// New returns the metrics of an app. They go to the global provider at the
// time of Start.
func New() *Metrics {
	return &Metrics{
		transitions: make(map[transition]int64),
		regErrors:   make(map[string]int64),
		startups:    make(map[string]time.Duration),
	}
}

// Start creates the instruments, records the startup durations and reports
// until Stop. A failure is logged and only disables the metrics. read
// describes the app at each collection. states lists every state a module can
// be in: each is reported, as 0 when it is not the current one.
func (m *Metrics) Start(ctx context.Context, states []string, read func() Snapshot) {
	if err := m.start(ctx, states, read); err != nil {
		logger.Warn(ctx, "app metrics disabled", "err", err)
	}
}

func (m *Metrics) start(ctx context.Context, states []string, read func() Snapshot) error {
	meter := otel.GetMeterProvider().Meter(MeterName)
	in, err := newInstruments(meter)
	if err != nil {
		return fmt.Errorf("chassis: metric: %w", err)
	}
	in.reg, err = meter.RegisterCallback(func(_ context.Context, o metric.Observer) error {
		m.observe(o, in, states, read())
		return nil
	}, in.up, in.state, in.transitions, in.degraded, in.regErrors, in.version)
	if err != nil {
		return fmt.Errorf("chassis: metric: %w", err)
	}
	m.mu.Lock()
	m.inst = in
	startups := m.startups
	m.startups = nil
	m.mu.Unlock()
	for module, took := range startups {
		in.startup.Record(ctx, took.Seconds(), metric.WithAttributes(attribute.String("module", module)))
	}
	return nil
}

// Stop ends the reports. It does nothing when they have not started.
func (m *Metrics) Stop() {
	m.mu.Lock()
	in := m.inst
	m.inst = nil
	m.mu.Unlock()
	if in != nil {
		_ = in.reg.Unregister()
	}
}

func newInstruments(meter metric.Meter) (*instruments, error) {
	in := &instruments{}
	errs := make([]error, 9)
	in.up, errs[0] = meter.Int64ObservableGauge("chassis.module.up",
		metric.WithDescription("1 while the module runs, else 0."))
	in.state, errs[1] = meter.Int64ObservableGauge("chassis.module.state",
		metric.WithDescription("1 for the current lifecycle state of the module, else 0."))
	in.transitions, errs[2] = meter.Int64ObservableCounter("chassis.lifecycle.transitions",
		metric.WithDescription("Module lifecycle state changes."))
	in.degraded, errs[3] = meter.Int64ObservableGauge("chassis.degraded.modules",
		metric.WithDescription("Number of optional modules that have failed."))
	in.regErrors, errs[4] = meter.Int64ObservableCounter("chassis.registration.errors",
		metric.WithDescription("Failed Register calls."))
	in.version, errs[5] = meter.Int64ObservableGauge("chassis.version",
		metric.WithDescription("Always 1; the version attribute is the chassis module version."))
	in.startup, errs[6] = meter.Float64Histogram("chassis.startup.duration", metric.WithUnit("s"),
		metric.WithDescription("Time from Validate to ready, per module."),
		metric.WithExplicitBucketBoundaries(durationBuckets...))
	in.shutdown, errs[7] = meter.Float64Histogram("chassis.shutdown.duration", metric.WithUnit("s"),
		metric.WithDescription("Time Stop took, per module."),
		metric.WithExplicitBucketBoundaries(durationBuckets...))
	in.health, errs[8] = meter.Int64Gauge("chassis.health.check.status",
		metric.WithDescription("1 when the health check passed the last time it ran, else 0."))
	return in, errors.Join(errs...)
}

// observe reports the counts and s.
func (m *Metrics) observe(o metric.Observer, in *instruments, states []string, s Snapshot) {
	m.mu.Lock()
	transitions, regErrors := maps.Clone(m.transitions), maps.Clone(m.regErrors)
	m.mu.Unlock()

	for _, mod := range s.Modules {
		criticality := "required"
		if mod.Optional {
			criticality = "optional"
		}
		attrs := attribute.NewSet(attribute.String("module", mod.Name), attribute.String("criticality", criticality))
		o.ObserveInt64(in.up, oneIf(mod.Up), metric.WithAttributeSet(attrs))
		for _, state := range states {
			o.ObserveInt64(in.state, oneIf(mod.State == state),
				metric.WithAttributeSet(attrs), metric.WithAttributes(attribute.String("state", state)))
		}
	}
	for t, n := range transitions {
		o.ObserveInt64(in.transitions, n, metric.WithAttributes(
			attribute.String("module", t.module), attribute.String("from", t.from), attribute.String("to", t.to)))
	}
	for reason, n := range regErrors {
		o.ObserveInt64(in.regErrors, n, metric.WithAttributes(attribute.String("reason", reason)))
	}
	o.ObserveInt64(in.degraded, int64(s.Degraded))

	version := buildinfo.Read().Chassis
	if version == "" {
		version = "unknown"
	}
	o.ObserveInt64(in.version, 1, metric.WithAttributes(attribute.String("version", version)))
}

// CountTransition counts a state change of a module.
func (m *Metrics) CountTransition(module, from, to string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.transitions[transition{module: module, from: from, to: to}]++
}

// CountRegistrationError counts a failed Register call by reason.
func (m *Metrics) CountRegistrationError(err error) {
	reason := "invalid"
	switch {
	case errors.Is(err, apperr.ErrDuplicateModule):
		reason = "duplicate"
	case errors.Is(err, apperr.ErrRegistrationClosed):
		reason = "after_run"
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.regErrors[reason]++
}

// RecordStartup keeps how long a module took from Validate to ready. Call it
// before Start, which records it.
func (m *Metrics) RecordStartup(module string, took time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.inst == nil {
		m.startups[module] = took
	}
}

// RecordShutdown records how long Stop of a module took.
func (m *Metrics) RecordShutdown(ctx context.Context, module string, took time.Duration) {
	if in := m.instruments(); in != nil {
		in.shutdown.Record(ctx, took.Seconds(), metric.WithAttributes(attribute.String("module", module)))
	}
}

// RecordHealth sets the health check status gauge from a health report.
func (m *Metrics) RecordHealth(ctx context.Context, results []health.Result) {
	in := m.instruments()
	if in == nil {
		return
	}
	for _, r := range results {
		in.health.Record(ctx, oneIf(r.Status == health.StatusHealthy),
			metric.WithAttributes(attribute.String("check", r.Name), attribute.Bool("optional", r.Optional)))
	}
}

func (m *Metrics) instruments() *instruments {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.inst
}

func oneIf(b bool) int64 {
	if b {
		return 1
	}
	return 0
}
