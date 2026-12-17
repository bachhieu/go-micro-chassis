package scheduler_test

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/bachhieu/go-micro-chassis/scheduler"
)

// TestDurationTellsFastFromSlowJobs checks that the buckets are in seconds.
func TestDurationTellsFastFromSlowJobs(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		reader := metric.NewManualReader()
		mp := metric.NewMeterProvider(metric.WithReader(reader))
		s := newScheduler(scheduler.WithMeterProvider(mp))
		for name, d := range map[string]time.Duration{"fast": 20 * time.Millisecond, "slow": 400 * time.Millisecond} {
			if err := s.Add(name, "@every 1m", func(context.Context) error { time.Sleep(d); return nil }); err != nil {
				t.Fatal(err)
			}
		}
		stop := start(t, s)
		advance(time.Minute + time.Second)
		if err := stop(context.Background()); err != nil {
			t.Fatal(err)
		}

		var rm metricdata.ResourceMetrics
		if err := reader.Collect(context.Background(), &rm); err != nil {
			t.Fatal(err)
		}
		used := map[float64]bool{} // upper bounds of the buckets that are not empty
		for _, m := range rm.ScopeMetrics[0].Metrics {
			if m.Name != "chassis.scheduler.run.duration" {
				continue
			}
			for _, p := range m.Data.(metricdata.Histogram[float64]).DataPoints {
				for i, n := range p.BucketCounts {
					if n > 0 {
						used[p.Bounds[i]] = true
					}
				}
			}
		}
		if len(used) != 2 || !used[0.025] || !used[0.5] {
			t.Errorf("20ms and 400ms are in the buckets up to %v, want 0.025 and 0.5", used)
		}
	})
}
