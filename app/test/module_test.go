package app_test

import (
	"context"
	"strings"
	"testing"

	"github.com/bachhieu/go-micro-chassis/app"
)

// noopModule is a minimal module used to check that the contract can be
// implemented with plain Go types.
type noopModule struct{ name string }

func (m noopModule) Name() string                              { return m.name }
func (noopModule) Category() string                            { return "test" }
func (noopModule) Init(context.Context) error                  { return nil }
func (noopModule) Start(_ context.Context, ready func()) error { ready(); return nil }
func (noopModule) Stop(context.Context) error                  { return nil }
func (noopModule) Validate(context.Context) error              { return nil }
func (noopModule) Check(context.Context) error                 { return nil }

var (
	_ app.Module        = noopModule{}
	_ app.Validator     = noopModule{}
	_ app.HealthChecker = noopModule{}
)

func TestNoopModuleLifecycle(t *testing.T) {
	t.Parallel()

	var m app.Module = noopModule{name: "noop"}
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

// Not parallel: it replaces the logger of the process.
func TestInitDurationIsLogged(t *testing.T) {
	svc := app.New()
	logs := captureLogs(t)
	if err := svc.Register(newFake(t, &recorder{}, "db")); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := runApp(ctx, svc)
	waitRunning(t, svc)
	cancel()
	if err := result(t, done); err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(logs.String()) {
		if strings.Contains(line, `msg="module initialized"`) && strings.Contains(line, "module=db took=") {
			return
		}
	}
	t.Errorf("init duration not logged: %s", logs.String())
}
