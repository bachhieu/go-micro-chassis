package worker

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/bachhieu/go-micro-chassis/app/apperr"
)

// MeterName is the instrumentation scope of the worker metrics.
const MeterName = "github.com/bachhieu/go-micro-chassis/worker"

// Task results, the result attribute of chassis.worker.tasks.
const (
	resultOK      = "ok"
	resultError   = "error"
	resultPanic   = "panic"
	resultDropped = "dropped"
)

// WithMeterProvider sets where the pool metrics go. The default is the
// global provider (otel.GetMeterProvider), a no-op until an SDK installs
// one.
//
// Metrics, as named by the Prometheus exporter:
//
//	chassis_worker_tasks_total{pool, result}   result: ok, error, panic, dropped
//	chassis_worker_task_duration_seconds{pool} histogram of run time
//	chassis_worker_queue_length{pool}          tasks waiting for a worker
func WithMeterProvider(mp metric.MeterProvider) Option {
	return func(p *Pool) {
		if mp != nil {
			p.meterProvider = mp
		}
	}
}

type poolMetrics struct {
	tasks    metric.Int64Counter
	duration metric.Float64Histogram
	pool     metric.MeasurementOption
	results  map[string]metric.AddOption
	reg      metric.Registration
}

// newMetrics creates the instruments of p; the queue length is observed
// until unregister.
func (p *Pool) newMetrics() (*poolMetrics, error) {
	mp := p.meterProvider
	if mp == nil {
		mp = otel.GetMeterProvider()
	}
	meter := mp.Meter(MeterName)
	m := &poolMetrics{pool: metric.WithAttributes(attribute.String("pool", p.name)), results: map[string]metric.AddOption{}}
	for _, r := range []string{resultOK, resultError, resultPanic, resultDropped} {
		m.results[r] = metric.WithAttributes(attribute.String("pool", p.name), attribute.String("result", r))
	}
	var err error
	if m.tasks, err = meter.Int64Counter("chassis.worker.tasks",
		metric.WithDescription("Tasks handled, by result.")); err != nil {
		return nil, fmt.Errorf("worker %s: metric: %w", p.name, err)
	}
	if m.duration, err = meter.Float64Histogram("chassis.worker.task.duration", metric.WithUnit("s"),
		metric.WithDescription("Run time of tasks."),
		// In seconds: the default boundaries are for milliseconds.
		metric.WithExplicitBucketBoundaries(0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 300)); err != nil {
		return nil, fmt.Errorf("worker %s: metric: %w", p.name, err)
	}
	queue, err := meter.Int64ObservableGauge("chassis.worker.queue.length",
		metric.WithDescription("Tasks waiting for a free worker."))
	if err != nil {
		return nil, fmt.Errorf("worker %s: metric: %w", p.name, err)
	}
	observe := metric.WithAttributes(attribute.String("pool", p.name))
	if m.reg, err = meter.RegisterCallback(func(_ context.Context, o metric.Observer) error {
		o.ObserveInt64(queue, int64(len(p.queue)), observe)
		return nil
	}, queue); err != nil {
		return nil, fmt.Errorf("worker %s: metric: %w", p.name, err)
	}
	return m, nil
}

// record counts a finished task.
func (m *poolMetrics) record(ctx context.Context, err error, took time.Duration) {
	result := resultOK
	switch {
	case errors.Is(err, &apperr.Error{Code: apperr.CodePanic}):
		result = resultPanic
	case err != nil:
		result = resultError
	}
	m.tasks.Add(ctx, 1, m.results[result])
	m.duration.Record(ctx, took.Seconds(), m.pool)
}

// dropped counts n tasks dropped on shutdown.
func (m *poolMetrics) dropped(ctx context.Context, n int64) {
	m.tasks.Add(ctx, n, m.results[resultDropped])
}

func (m *poolMetrics) unregister() { _ = m.reg.Unregister() }
