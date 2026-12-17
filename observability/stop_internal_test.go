package observability

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	otellog "go.opentelemetry.io/otel/log"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

// The exporters below wait for a collector that never answers.

type hangingLogs struct{ memExporter }

func (*hangingLogs) Export(ctx context.Context, _ []sdklog.Record) error { return hang(ctx) }

type hangingSpans struct{}

func (hangingSpans) ExportSpans(ctx context.Context, _ []sdktrace.ReadOnlySpan) error {
	return hang(ctx)
}
func (hangingSpans) Shutdown(context.Context) error { return nil }

type hangingMetrics struct{}

func (hangingMetrics) Temporality(k sdkmetric.InstrumentKind) metricdata.Temporality {
	return sdkmetric.DefaultTemporalitySelector(k)
}

func (hangingMetrics) Aggregation(k sdkmetric.InstrumentKind) sdkmetric.Aggregation {
	return sdkmetric.DefaultAggregationSelector(k)
}

func (hangingMetrics) Export(ctx context.Context, _ *metricdata.ResourceMetrics) error {
	return hang(ctx)
}
func (hangingMetrics) ForceFlush(context.Context) error { return nil }
func (hangingMetrics) Shutdown(context.Context) error   { return nil }

func hang(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}

// TestStopWithoutCollectorWarnsInTime sets slog.Default: it does not run in
// parallel.
func TestStopWithoutCollectorWarnsInTime(t *testing.T) {
	tests := []struct {
		name     string
		deadline time.Duration // of the ctx given to Stop
		want     time.Duration
	}{
		{name: "flush timeout", deadline: time.Minute, want: flushTimeout},
		{name: "shutdown deadline is closer", deadline: time.Second, want: time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			prev := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
			t.Cleanup(func() { slog.SetDefault(prev) })

			synctest.Test(t, func(t *testing.T) {
				p := New(WithoutGlobal())
				p.lp = sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewBatchProcessor(&hangingLogs{})))
				p.tp = sdktrace.NewTracerProvider(sdktrace.WithBatcher(hangingSpans{}))
				p.mp = sdkmetric.NewMeterProvider(sdkmetric.WithReader(sdkmetric.NewPeriodicReader(hangingMetrics{})))
				emit(t, p)

				ctx, cancel := context.WithTimeout(t.Context(), tt.deadline)
				defer cancel()
				begin := time.Now()
				for range 2 {
					if err := p.Stop(ctx); err != nil {
						t.Errorf("Stop = %v, want nil", err)
					}
				}
				if took := time.Since(begin); took != tt.want {
					t.Errorf("Stop took %s, want %s", took, tt.want)
				}
				// The SDK ends the export of the spans on its own timeout, 30s.
				time.Sleep(time.Minute)
			})

			got := out.String()
			if strings.Count(got, "last telemetry not exported") != 1 || !strings.Contains(got, "level=WARN") {
				t.Errorf("log = %q, want one warning", got)
			}
			for _, signal := range []string{"logs: ", "traces: ", "metrics: "} {
				if !strings.Contains(got, signal) {
					t.Errorf("log = %q, does not name %q", got, signal)
				}
			}
		})
	}
}

// emit records one log record, span and measurement to flush.
func emit(t *testing.T, p *Provider) {
	t.Helper()
	ctx := t.Context()
	var r otellog.Record
	p.lp.Logger("test").Emit(ctx, r)
	_, span := p.tp.Tracer("test").Start(ctx, "test")
	span.End()
	counter, err := p.mp.Meter("test").Int64Counter("test")
	if err != nil {
		t.Fatal(err)
	}
	counter.Add(ctx, 1)
}
