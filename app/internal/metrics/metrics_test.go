package metrics_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"

	"github.com/bachhieu/go-micro-chassis/app/apperr"
	"github.com/bachhieu/go-micro-chassis/app/health"
	"github.com/bachhieu/go-micro-chassis/app/internal/metrics"
	"github.com/bachhieu/go-micro-chassis/chassistest"
)

// globalMetrics records the metrics of the global meter provider until the
// test ends. Tests that call it are not parallel.
func globalMetrics(t *testing.T) *chassistest.Metrics {
	t.Helper()
	m := chassistest.NewMetrics(t)
	prev := otel.GetMeterProvider()
	otel.SetMeterProvider(m.Provider)
	t.Cleanup(func() { otel.SetMeterProvider(prev) })
	return m
}

func TestMetrics(t *testing.T) {
	reader := globalMetrics(t)
	m := metrics.New()
	read := func() metrics.Snapshot {
		return metrics.Snapshot{
			Modules: []metrics.Module{
				{Name: "db", Up: true, State: "running"},
				{Name: "cache", Optional: true, State: "failed"},
			},
			Degraded: 1,
		}
	}

	// Before Start, as during startup: kept until then.
	m.CountTransition("db", "created", "running")
	m.CountRegistrationError(apperr.ErrDuplicateModule)
	m.CountRegistrationError(apperr.ErrRegistrationClosed)
	m.CountRegistrationError(errors.New("no name"))
	m.RecordStartup("db", time.Second)
	m.Start(context.Background(), []string{"running", "failed"}, read)
	ctx := context.Background()
	m.RecordShutdown(ctx, "db", time.Second)
	m.RecordHealth(ctx, []health.Result{{Name: "db", Status: health.StatusHealthy}})

	db := []attribute.KeyValue{attribute.String("module", "db"), attribute.String("criticality", "required")}
	cache := []attribute.KeyValue{attribute.String("module", "cache"), attribute.String("criticality", "optional")}
	state := func(module []attribute.KeyValue, s string) []attribute.KeyValue {
		return append(module[:2:2], attribute.String("state", s))
	}
	tests := []struct {
		name  string
		attrs []attribute.KeyValue
		want  float64
	}{
		{"chassis.module.up", db, 1},
		{"chassis.module.up", cache, 0},
		{"chassis.module.state", state(db, "running"), 1},
		{"chassis.module.state", state(db, "failed"), 0},
		{"chassis.module.state", state(cache, "failed"), 1},
		{"chassis.lifecycle.transitions", []attribute.KeyValue{
			attribute.String("module", "db"), attribute.String("from", "created"), attribute.String("to", "running"),
		}, 1},
		{"chassis.degraded.modules", nil, 1},
		{"chassis.registration.errors", []attribute.KeyValue{attribute.String("reason", "duplicate")}, 1},
		{"chassis.registration.errors", []attribute.KeyValue{attribute.String("reason", "after_run")}, 1},
		{"chassis.registration.errors", []attribute.KeyValue{attribute.String("reason", "invalid")}, 1},
		// Histograms: the number of records.
		{"chassis.startup.duration", []attribute.KeyValue{attribute.String("module", "db")}, 1},
		{"chassis.shutdown.duration", []attribute.KeyValue{attribute.String("module", "db")}, 1},
		{"chassis.health.check.status", []attribute.KeyValue{attribute.String("check", "db"), attribute.Bool("optional", false)}, 1},
	}
	for _, tt := range tests {
		if got, ok := reader.Value(t, tt.name, tt.attrs...); !ok || got != tt.want {
			t.Errorf("%s%v = %v (found %t), want %v", tt.name, tt.attrs, got, ok, tt.want)
		}
	}

	m.Stop()
	m.Stop() // no effect
	m.RecordShutdown(ctx, "db", time.Second)
	if _, ok := reader.Value(t, "chassis.module.up", db...); ok {
		t.Error("chassis.module.up still reported after Stop")
	}
}
