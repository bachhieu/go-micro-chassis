package scheduler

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

// MeterName is the instrumentation scope of the scheduler metrics.
const MeterName = "github.com/bachhieu/go-micro-chassis/scheduler"

// WithMeterProvider sets where the scheduler metrics go. The default is the
// global provider (otel.GetMeterProvider), a no-op until an SDK installs
// one.
//
// Metrics, as named by the Prometheus exporter:
//
//	chassis_scheduler_runs_total{scheduler, job, result}  result: ok, error, panic, skipped
//	chassis_scheduler_run_duration_seconds{scheduler, job} histogram of run time
//	chassis_scheduler_last_success_seconds{scheduler, job} Unix time of the last success
//	chassis_scheduler_leader{scheduler}                    1 when this replica runs the jobs; only with single_replica
func WithMeterProvider(mp metric.MeterProvider) Option {
	return func(s *Scheduler) {
		if mp != nil {
			s.meterProvider = mp
		}
	}
}

type schedulerMetrics struct {
	runs     metric.Int64Counter
	duration metric.Float64Histogram
	reg      metric.Registration
}

// newMetrics creates the instruments of s; the last success times are
// observed until unregister. It runs in Init, once the jobs are known.
func (s *Scheduler) newMetrics() (*schedulerMetrics, error) {
	mp := s.meterProvider
	if mp == nil {
		mp = otel.GetMeterProvider()
	}
	meter := mp.Meter(MeterName)
	m := &schedulerMetrics{}
	var err error
	if m.runs, err = meter.Int64Counter("chassis.scheduler.runs",
		metric.WithDescription("Due runs, by result.")); err != nil {
		return nil, fmt.Errorf("scheduler %s: metric: %w", s.name, err)
	}
	if m.duration, err = meter.Float64Histogram("chassis.scheduler.run.duration", metric.WithUnit("s"),
		metric.WithDescription("Run time of jobs."),
		// In seconds: the default boundaries are for milliseconds.
		metric.WithExplicitBucketBoundaries(0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 300)); err != nil {
		return nil, fmt.Errorf("scheduler %s: metric: %w", s.name, err)
	}
	last, err := meter.Float64ObservableGauge("chassis.scheduler.last.success", metric.WithUnit("s"),
		metric.WithDescription("Unix time of the last successful run; absent before the first."))
	if err != nil {
		return nil, fmt.Errorf("scheduler %s: metric: %w", s.name, err)
	}
	leader, err := meter.Int64ObservableGauge("chassis.scheduler.leader",
		metric.WithDescription("1 when this replica runs the jobs, 0 when another one does. Only with single_replica."))
	if err != nil {
		return nil, fmt.Errorf("scheduler %s: metric: %w", s.name, err)
	}
	if m.reg, err = meter.RegisterCallback(func(_ context.Context, o metric.Observer) error {
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, name := range s.order {
			if t := s.jobs[name].stats.LastSuccess; !t.IsZero() {
				o.ObserveFloat64(last, float64(t.UnixNano())/1e9, s.jobs[name].attrs)
			}
		}
		if s.locker != nil {
			var n int64
			if s.leading.Load() {
				n = 1
			}
			o.ObserveInt64(leader, n, metric.WithAttributes(attribute.String("scheduler", s.name)))
		}
		return nil
	}, last, leader); err != nil {
		return nil, fmt.Errorf("scheduler %s: metric: %w", s.name, err)
	}
	return m, nil
}

// jobAttrs returns the attributes of a job, plus the result when not empty.
func (s *Scheduler) jobAttrs(job, result string) metric.MeasurementOption {
	kv := []attribute.KeyValue{attribute.String("scheduler", s.name), attribute.String("job", job)}
	if result != "" {
		kv = append(kv, attribute.String("result", result))
	}
	return metric.WithAttributes(kv...)
}

// record counts a finished run of j.
func (m *schedulerMetrics) record(ctx context.Context, s *Scheduler, j *job, err error, took time.Duration) {
	result := "ok"
	switch {
	case errors.Is(err, &apperr.Error{Code: apperr.CodePanic}):
		result = "panic"
	case err != nil:
		result = "error"
	}
	m.runs.Add(ctx, 1, s.jobAttrs(j.name, result))
	m.duration.Record(ctx, took.Seconds(), j.attrs)
}

// skipped counts a run skipped by OverlapSkip.
func (m *schedulerMetrics) skipped(ctx context.Context, s *Scheduler, j *job) {
	m.runs.Add(ctx, 1, s.jobAttrs(j.name, "skipped"))
}

func (m *schedulerMetrics) unregister() { _ = m.reg.Unregister() }
