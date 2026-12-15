package app

import (
	"context"
	"fmt"
	"slices"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// MeterName is the instrumentation scope of the app metrics.
const MeterName = "github.com/bachhieu/go-micro-chassis/app"

// WithMeterProvider sets where the app metrics go. The default is the
// global provider (otel.GetMeterProvider), a no-op until an SDK, such as the
// observability module, installs one.
//
// Metrics, as named by the Prometheus exporter:
//
//	chassis_module_up{module, criticality}  1 while the module runs, else 0
//	chassis_degraded_modules                number of failed optional modules
func WithMeterProvider(mp metric.MeterProvider) Option {
	return func(a *App) {
		if mp != nil {
			a.meterProvider = mp
		}
	}
}

// registerMetrics reports the module states while runs exist. The returned
// function unregisters the callback.
func (a *App) registerMetrics(runs []*moduleRun) (unregister func(), err error) {
	mp := a.meterProvider
	if mp == nil {
		mp = otel.GetMeterProvider()
	}
	meter := mp.Meter(MeterName)
	up, err := meter.Int64ObservableGauge("chassis.module.up",
		metric.WithDescription("1 while the module runs, else 0."))
	if err != nil {
		return nil, fmt.Errorf("chassis: metric: %w", err)
	}
	degraded, err := meter.Int64ObservableGauge("chassis.degraded.modules",
		metric.WithDescription("Number of optional modules that have failed."))
	if err != nil {
		return nil, fmt.Errorf("chassis: metric: %w", err)
	}

	attrs := make([]metric.ObserveOption, len(runs))
	for i, r := range runs {
		criticality := "required"
		if r.optional {
			criticality = "optional"
		}
		attrs[i] = metric.WithAttributes(attribute.String("module", r.name), attribute.String("criticality", criticality))
	}
	reg, err := meter.RegisterCallback(func(_ context.Context, o metric.Observer) error {
		running := a.State() == StateRunning
		failed := a.Degraded()
		for i, r := range runs {
			var v int64
			if running && !slices.Contains(failed, r.name) {
				v = 1
			}
			o.ObserveInt64(up, v, attrs[i])
		}
		o.ObserveInt64(degraded, int64(len(failed)))
		return nil
	}, up, degraded)
	if err != nil {
		return nil, fmt.Errorf("chassis: metric: %w", err)
	}
	return func() { _ = reg.Unregister() }, nil
}
