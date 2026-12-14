package chassis_test

import (
	"context"
	"testing"

	chassis "github.com/bachhieu/go-micro-chassis"
)

// noopModule is a minimal module used to check that the contract can be
// implemented with plain Go types.
type noopModule struct{ name string }

func (m noopModule) Name() string                              { return m.name }
func (noopModule) Init(context.Context) error                  { return nil }
func (noopModule) Start(_ context.Context, ready func()) error { ready(); return nil }
func (noopModule) Stop(context.Context) error                  { return nil }
func (noopModule) DependsOn() []string                         { return nil }
func (noopModule) Validate(context.Context) error              { return nil }
func (noopModule) Check(context.Context) error                 { return nil }

var (
	_ chassis.Module             = noopModule{}
	_ chassis.DependencyProvider = noopModule{}
	_ chassis.Validator          = noopModule{}
	_ chassis.HealthChecker      = noopModule{}
)

func TestNoopModuleLifecycle(t *testing.T) {
	t.Parallel()

	var m chassis.Module = noopModule{name: "noop"}
	ctx := context.Background()

	if err := m.Init(ctx); err != nil {
		t.Fatalf("Init: %v", err)
	}

	readyCalls := 0
	if err := m.Start(ctx, func() { readyCalls++ }); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if readyCalls != 1 {
		t.Fatalf("ready called %d times, want 1", readyCalls)
	}

	if err := m.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}
