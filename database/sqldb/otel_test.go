package sqldb

import (
	"context"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	semconv "go.opentelemetry.io/otel/semconv/v1.45.0"
)

const updateSQL = "UPDATE orders SET status = $1 WHERE id = $2"

// execTraced runs updateSQL with a secret argument under a parent span on a
// manager built with opts, and returns the parent and the ended spans.
func execTraced(t *testing.T, opts ...Option) (sdktrace.ReadOnlySpan, tracetest.SpanStubs) {
	t.Helper()
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	m, _ := newTestManager(t, append(opts, WithConfig(clients("master")), WithTracerProvider(tp))...)
	if err := m.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Stop(context.Background()) })
	db, err := m.Client("master")
	if err != nil {
		t.Fatal(err)
	}

	ctx, parent := tp.Tracer("test").Start(context.Background(), "handler")
	if _, err := db.ExecContext(ctx, updateSQL, "s3cret-value", 42); err != nil {
		t.Fatalf("ExecContext: %v", err)
	}
	parent.End()
	if err := m.Check(ctx); err != nil {
		t.Fatalf("Check: %v", err)
	}
	return parent.(sdktrace.ReadOnlySpan), exp.GetSpans()
}

func findSpan(spans tracetest.SpanStubs, name string) (tracetest.SpanStub, bool) {
	for _, s := range spans {
		if s.Name == name {
			return s, true
		}
	}
	return tracetest.SpanStub{}, false
}

func spanAttr(s tracetest.SpanStub, key attribute.Key) (attribute.Value, bool) {
	for _, kv := range s.Attributes {
		if kv.Key == key {
			return kv.Value, true
		}
	}
	return attribute.Value{}, false
}

func TestQueryWithoutSpanIsNotTraced(t *testing.T) {
	t.Parallel()
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	m, _ := newTestManager(t, WithConfig(clients("master")), WithTracerProvider(tp))
	if err := m.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Stop(context.Background()) })
	db, err := m.Client("master")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := db.ExecContext(context.Background(), updateSQL, "s3cret-value", 42); err != nil {
		t.Fatalf("ExecContext: %v", err)
	}
	if spans := exp.GetSpans(); len(spans) != 0 {
		t.Errorf("statements without a span in the context made %d spans: %v", len(spans), spans.Snapshots())
	}
}

func TestQueryIsTracedAsChildWithoutArgs(t *testing.T) {
	t.Parallel()
	parent, spans := execTraced(t)

	exec, ok := findSpan(spans, "sql.conn.exec")
	if !ok {
		t.Fatalf("no sql.conn.exec span in %v", spans.Snapshots())
	}
	if exec.Parent.SpanID() != parent.SpanContext().SpanID() || exec.SpanContext.TraceID() != parent.SpanContext().TraceID() {
		t.Error("exec span is not a child of the context span")
	}
	if v, _ := spanAttr(exec, semconv.DBQueryTextKey); v.AsString() != updateSQL {
		t.Errorf("db.query.text = %q, want %q", v.AsString(), updateSQL)
	}
	if v, _ := spanAttr(exec, semconv.DBSystemNameKey); v.AsString() != "postgresql" {
		t.Errorf("db.system.name = %q, want postgresql", v.AsString())
	}
	if v, _ := spanAttr(exec, semconv.DBClientConnectionPoolNameKey); v.AsString() != "master" {
		t.Errorf("db.client.connection.pool.name = %q, want master", v.AsString())
	}
	for _, s := range spans {
		if s.Name == "sql.conn.ping" {
			t.Error("ping is traced")
		}
		for _, kv := range s.Attributes {
			if v := kv.Value.String(); strings.Contains(v, "s3cret") || strings.Contains(v, "dsn-master") {
				t.Errorf("span %s records an argument or the DSN: %s=%s", s.Name, kv.Key, v)
			}
		}
	}
}

func TestWithoutQueryTextOmitsStatement(t *testing.T) {
	t.Parallel()
	_, spans := execTraced(t, WithoutQueryText())
	exec, ok := findSpan(spans, "sql.conn.exec")
	if !ok {
		t.Fatalf("no sql.conn.exec span in %v", spans.Snapshots())
	}
	if v, ok := spanAttr(exec, semconv.DBQueryTextKey); ok {
		t.Errorf("db.query.text = %q, want none", v.AsString())
	}
}

// poolGauge returns the db.client.connection.count value of client name and
// connection state, and whether it was reported.
func poolGauge(t *testing.T, rm metricdata.ResourceMetrics, name, state string) (int64, bool) {
	t.Helper()
	for _, sm := range rm.ScopeMetrics {
		for _, mt := range sm.Metrics {
			if mt.Name != "db.client.connection.count" {
				continue
			}
			g, ok := mt.Data.(metricdata.Sum[int64])
			if !ok || g.IsMonotonic {
				t.Fatalf("db.client.connection.count is %T, want an int64 up-down counter", mt.Data)
			}
			for _, dp := range g.DataPoints {
				pool, _ := dp.Attributes.Value(semconv.DBClientConnectionPoolNameKey)
				if sys, _ := dp.Attributes.Value(semconv.DBSystemNameKey); sys.AsString() == "" {
					t.Errorf("db.client.connection.count without db.system.name: %v", dp.Attributes.ToSlice())
				}
				st, _ := dp.Attributes.Value("db.client.connection.state")
				if pool.AsString() == name && st.AsString() == state {
					return dp.Value, true
				}
			}
		}
	}
	return 0, false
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

func TestPoolMetricsAreReportedUntilStop(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })

	m, _ := newTestManager(t, WithConfig(clients("master", "replica")), WithMeterProvider(mp))
	if err := m.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	db, err := m.Client("master")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(context.Background(), updateSQL, 1, 2); err != nil {
		t.Fatal(err)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"master", "replica"} {
		if idle, ok := poolGauge(t, rm, name, "idle"); !ok || idle < 1 {
			t.Errorf("%s idle connections = %d (reported %v), want >= 1", name, idle, ok)
		}
		if _, ok := poolGauge(t, rm, name, "used"); !ok {
			t.Errorf("%s in-use connections not reported", name)
		}
	}
	for _, name := range []string{"db.client.operation.duration", "db.client.connection.limit", "chassis.db.connection.waits", "chassis.db.connection.wait_time"} {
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
	if _, ok := poolGauge(t, rm, "master", "idle"); ok {
		t.Error("pool metrics still reported after Stop")
	}
}
