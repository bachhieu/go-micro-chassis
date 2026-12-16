package chassistest

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// Metrics records the metrics of a test in memory. Pass Provider to the
// code under test (worker.WithMeterProvider, ...), or set it with
// otel.SetMeterProvider for the app, and read the values with Value.
type Metrics struct {
	// Provider is the meter provider to pass to the code under test.
	Provider metric.MeterProvider
	reader   *sdkmetric.ManualReader
}

// NewMetrics returns an in-memory meter provider, shut down when the test
// ends.
func NewMetrics(t testing.TB) *Metrics {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })
	return &Metrics{Provider: mp, reader: reader}
}

// Value returns the value of the OTel metric name (e.g. "chassis.module.up")
// for the data point with exactly attrs: the sum of a counter, the last
// value of a gauge, or the count of a histogram. ok is false when there is
// no such point.
func (m *Metrics) Value(t testing.TB, name string, attrs ...attribute.KeyValue) (value float64, ok bool) {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := m.reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	want := attribute.NewSet(attrs...)
	for _, sm := range rm.ScopeMetrics {
		for _, md := range sm.Metrics {
			if md.Name != name {
				continue
			}
			switch data := md.Data.(type) {
			case metricdata.Sum[int64]:
				return point(data.DataPoints, want)
			case metricdata.Sum[float64]:
				return point(data.DataPoints, want)
			case metricdata.Gauge[int64]:
				return point(data.DataPoints, want)
			case metricdata.Gauge[float64]:
				return point(data.DataPoints, want)
			case metricdata.Histogram[float64]:
				for _, dp := range data.DataPoints {
					if dp.Attributes.Equals(&want) {
						return float64(dp.Count), true
					}
				}
			}
		}
	}
	return 0, false
}

func point[N int64 | float64](points []metricdata.DataPoint[N], want attribute.Set) (float64, bool) {
	for _, dp := range points {
		if dp.Attributes.Equals(&want) {
			return float64(dp.Value), true
		}
	}
	return 0, false
}
