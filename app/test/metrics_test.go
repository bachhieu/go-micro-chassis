package app_test

import (
	"context"
	"errors"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/app/buildinfo"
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

func TestModuleMetrics(t *testing.T) {
	m := globalMetrics(t)
	cache := chassistest.NewFakeModule("cache", chassistest.WithInitError(errors.New("redis down")))
	a := newTestApp()
	_ = a.Register(chassistest.NewFakeModule("db"))
	_ = a.RegisterOptional(cache)

	up := func(module, criticality string) float64 {
		t.Helper()
		v, ok := m.Value(t, "chassis.module.up", attribute.String("module", module), attribute.String("criticality", criticality))
		if !ok {
			t.Fatalf("no chassis.module.up for %s", module)
		}
		return v
	}

	stop := chassistest.Start(t, a)
	if up("db", "required") != 1 || up("cache", "optional") != 0 {
		t.Errorf("module up: db %v (want 1), cache %v (want 0, degraded)", up("db", "required"), up("cache", "optional"))
	}
	if v, _ := m.Value(t, "chassis.degraded.modules"); v != 1 {
		t.Errorf("chassis.degraded.modules = %v, want 1", v)
	}

	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Value(t, "chassis.module.up", attribute.String("module", "db"), attribute.String("criticality", "required")); ok {
		t.Error("module metrics still reported after the app stopped")
	}
}

func TestLifecycleMetrics(t *testing.T) {
	m := globalMetrics(t)
	a := newTestApp(app.WithoutOptionalRetry())
	_ = a.Register(chassistest.NewFakeModule("db"))
	_ = a.RegisterOptional(chassistest.NewFakeModule("cache", chassistest.WithInitError(errors.New("redis down"))))
	if err := a.Register(chassistest.NewFakeModule("db")); err == nil {
		t.Fatal("duplicate Register succeeded")
	}

	value := func(name string, attrs ...attribute.KeyValue) float64 {
		t.Helper()
		v, ok := m.Value(t, name, attrs...)
		if !ok {
			t.Fatalf("no %s %v", name, attrs)
		}
		return v
	}
	state := func(module, criticality, s string) float64 {
		t.Helper()
		return value("chassis.module.state", attribute.String("module", module), attribute.String("criticality", criticality), attribute.String("state", s))
	}
	moved := func(module, from, to string) float64 {
		t.Helper()
		return value("chassis.lifecycle.transitions", attribute.String("module", module), attribute.String("from", from), attribute.String("to", to))
	}

	stop := chassistest.Start(t, a)

	if state("db", "required", "running") != 1 || state("db", "required", "created") != 0 {
		t.Error("db should be in state running only")
	}
	if state("cache", "optional", "failed") != 1 {
		t.Error("cache should be in state failed")
	}
	if moved("db", "created", "initialized") != 1 || moved("db", "initialized", "running") != 1 || moved("cache", "created", "failed") != 1 {
		t.Error("missing startup transitions")
	}
	if v := value("chassis.registration.errors", attribute.String("reason", "duplicate")); v != 1 {
		t.Errorf("registration errors = %v, want 1", v)
	}
	if v := value("chassis.startup.duration", attribute.String("module", "db")); v != 1 {
		t.Errorf("startup duration samples for db = %v, want 1", v)
	}
	if _, ok := m.Value(t, "chassis.startup.duration", attribute.String("module", "cache")); ok {
		t.Error("startup duration recorded for a module that never ran")
	}
	version := buildinfo.Read().Chassis
	if version == "" {
		version = "unknown"
	}
	if v := value("chassis.version", attribute.String("version", version)); v != 1 {
		t.Errorf("chassis.version = %v, want 1", v)
	}

	a.Health(context.Background())
	if v := value("chassis.health.check.status", attribute.String("check", "db"), attribute.Bool("optional", false)); v != 1 {
		t.Errorf("db health status = %v, want 1", v)
	}
	if v := value("chassis.health.check.status", attribute.String("check", "cache"), attribute.Bool("optional", true)); v != 0 {
		t.Errorf("cache health status = %v, want 0", v)
	}

	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if v := value("chassis.shutdown.duration", attribute.String("module", "db")); v != 1 {
		t.Errorf("shutdown duration samples for db = %v, want 1", v)
	}
	if _, ok := m.Value(t, "chassis.shutdown.duration", attribute.String("module", "cache")); ok {
		t.Error("shutdown duration recorded for a module whose Init failed")
	}
}
