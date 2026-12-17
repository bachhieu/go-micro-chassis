package noti

import (
	"context"
	"errors"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// TestObserverRecordsTheOutcome replaces the global provider: not parallel.
func TestObserverRecordsTheOutcome(t *testing.T) {
	reader := metric.NewManualReader()
	previous := otel.GetMeterProvider()
	otel.SetMeterProvider(metric.NewMeterProvider(metric.WithReader(reader)))
	t.Cleanup(func() { otel.SetMeterProvider(previous) })
	o, err := NewObserver("mail", "default")
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []error{nil, ErrRejected, context.DeadlineExceeded} {
		if err := o.Send(t.Context(), func(context.Context) error { return want }); !errors.Is(err, want) {
			t.Errorf("Send = %v, want %v", err, want)
		}
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &rm); err != nil {
		t.Fatal(err)
	}
	got := map[string]uint64{}
	for _, p := range rm.ScopeMetrics[0].Metrics[0].Data.(metricdata.Histogram[float64]).DataPoints {
		outcome, _ := p.Attributes.Value(attribute.Key("outcome"))
		got[outcome.AsString()] = p.Count
		if p.Bounds[0] >= 0.1 { // seconds, not milliseconds
			t.Errorf("buckets = %v", p.Bounds)
		}
	}
	if len(got) != 3 || got["ok"] != 1 || got["rejected"] != 1 || got["failed"] != 1 {
		t.Errorf("outcomes = %v, want one of each", got)
	}
}
