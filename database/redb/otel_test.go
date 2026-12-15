package redb

import (
	"context"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/bachhieu/go-micro-chassis/config"
)

func TestCommandIsTracedAsChildWithoutArgs(t *testing.T) {
	t.Parallel()
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	cfg := clients("cache")
	c := cfg.Clients["cache"]
	c.Password = config.Secret("hunter2")
	cfg.Clients["cache"] = c
	m, _ := newTestManager(t, WithConfig(cfg), WithTracerProvider(tp))
	if err := m.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	cache, err := m.Client("cache")
	if err != nil {
		t.Fatal(err)
	}

	ctx, parent := tp.Tracer("test").Start(context.Background(), "handler")
	if err := cache.Set(ctx, "user:42:token", "s3cret-value", 0).Err(); err != nil {
		t.Fatalf("Set: %v", err)
	}
	parent.End()
	if err := m.Check(ctx); err != nil {
		t.Fatalf("Check: %v", err)
	}

	spans := exp.GetSpans()
	var set *tracetest.SpanStub
	for i, s := range spans {
		switch strings.ToLower(s.Name) {
		case "set":
			set = &spans[i]
		case "ping", "auth":
			t.Errorf("%s is traced", s.Name)
		}
		for _, kv := range s.Attributes {
			if v := kv.Value.String(); strings.Contains(v, "s3cret") || strings.Contains(v, "user:42") || strings.Contains(v, "hunter2") {
				t.Errorf("span %s records an argument or the password: %s=%s", s.Name, kv.Key, v)
			}
		}
	}
	if set == nil {
		t.Fatalf("no set span in %v", spans.Snapshots())
	}
	p := parent.SpanContext()
	if set.Parent.SpanID() != p.SpanID() || set.SpanContext.TraceID() != p.TraceID() {
		t.Error("set span is not a child of the context span")
	}
}

// poolUsage returns the db.client.connection.count value of pool name and
// state, and whether it was reported.
func poolUsage(t *testing.T, rm metricdata.ResourceMetrics, name, state string) (int64, bool) {
	t.Helper()
	for _, sm := range rm.ScopeMetrics {
		for _, mt := range sm.Metrics {
			if mt.Name != "db.client.connection.count" {
				continue
			}
			sum, ok := mt.Data.(metricdata.Sum[int64])
			if !ok || sum.IsMonotonic {
				t.Fatalf("db.client.connection.count is %T, want an int64 up-down counter", mt.Data)
			}
			for _, dp := range sum.DataPoints {
				pool, _ := dp.Attributes.Value(attribute.Key("db.client.connection.pool.name"))
				st, _ := dp.Attributes.Value(attribute.Key("db.client.connection.state"))
				if sys, _ := dp.Attributes.Value(attribute.Key("db.system.name")); sys.AsString() != "redis" {
					t.Errorf("db.system.name = %q, want redis", sys.AsString())
				}
				if pool.AsString() == name && st.AsString() == state {
					return dp.Value, true
				}
			}
		}
	}
	return 0, false
}

func TestPoolMetricsAreReportedPerClient(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })

	m, _ := newTestManager(t, WithConfig(clients("cache", "sessions")), WithMeterProvider(mp))
	if err := m.Init(context.Background()); err != nil {
		t.Fatal(err)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"cache", "sessions"} {
		if idle, ok := poolUsage(t, rm, name, "idle"); !ok || idle < 1 {
			t.Errorf("%s idle connections = %d (reported %v), want >= 1", name, idle, ok)
		}
		if _, ok := poolUsage(t, rm, name, "used"); !ok {
			t.Errorf("%s used connections not reported", name)
		}
	}
	for _, name := range []string{"db.client.connection.pending_requests", "db.client.connection.timeouts", "chassis.db.connection.waits", "chassis.db.connection.wait_time"} {
		if !hasMetric(rm, name) {
			t.Errorf("metric %s not reported", name)
		}
	}

	if err := m.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	rm = metricdata.ResourceMetrics{}
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	if _, ok := poolUsage(t, rm, "cache", "idle"); ok {
		t.Error("pool metrics still reported after Stop")
	}
}

func hasMetric(rm metricdata.ResourceMetrics, name string) bool {
	for _, sm := range rm.ScopeMetrics {
		for _, mt := range sm.Metrics {
			if mt.Name == name {
				return true
			}
		}
	}
	return false
}
