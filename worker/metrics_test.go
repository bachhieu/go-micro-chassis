package worker_test

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/bachhieu/go-micro-chassis/worker"
)

// TestDurationTellsFastFromSlowTasks checks that the buckets are in seconds.
func TestDurationTellsFastFromSlowTasks(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		reader := metric.NewManualReader()
		mp := metric.NewMeterProvider(metric.WithReader(reader))
		p := newPool(worker.Config{Size: 1, QueueSize: 2, Drain: true}, worker.WithMeterProvider(mp))
		stop := start(t, p)
		for _, d := range []time.Duration{20 * time.Millisecond, 400 * time.Millisecond} {
			if err := p.Submit(context.Background(), func(context.Context) error { time.Sleep(d); return nil }); err != nil {
				t.Fatal(err)
			}
		}
		if err := stop(context.Background()); err != nil { // after the tasks
			t.Fatal(err)
		}

		var rm metricdata.ResourceMetrics
		if err := reader.Collect(context.Background(), &rm); err != nil {
			t.Fatal(err)
		}
		used := map[float64]bool{} // upper bounds of the buckets that are not empty
		for _, m := range rm.ScopeMetrics[0].Metrics {
			if m.Name != "chassis.worker.task.duration" {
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
