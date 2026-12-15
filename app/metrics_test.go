package app_test

import (
	"errors"
	"testing"

	"go.opentelemetry.io/otel/attribute"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/logger"
)

func TestModuleMetrics(t *testing.T) {
	t.Parallel()

	m := chassistest.NewMetrics(t)
	cache := chassistest.NewFakeModule("cache", chassistest.WithInitError(errors.New("redis down")))
	a := app.New(app.WithLogger(logger.Nop()), app.WithBanner(false), app.WithMeterProvider(m.Provider))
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
