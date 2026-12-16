package app_test

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/bachhieu/go-micro-chassis/app"
)

// infoModule records the metadata found in the context of each phase.
type infoModule struct {
	mu  sync.Mutex
	got map[string]app.Config
}

func (m *infoModule) Name() string { return "info" }

func (m *infoModule) record(ctx context.Context, phase string) {
	info, _ := app.ConfigFromContext(ctx)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.got[phase] = info
}

func (m *infoModule) Init(ctx context.Context) error { m.record(ctx, "init"); return nil }

func (m *infoModule) Start(ctx context.Context, _ func()) error { m.record(ctx, "start"); return nil }

func (m *infoModule) Stop(ctx context.Context) error { m.record(ctx, "stop"); return nil }

func TestModulesGetConfigInContext(t *testing.T) {
	t.Parallel()

	a := newTestApp(app.WithName("svc"), app.WithVersion("1.2.3"))
	if a.Config().Name != "svc" || a.Config().Version != "1.2.3" || a.Config().InstanceID == "" {
		t.Fatalf("Config = %+v", a.Config())
	}
	m := &infoModule{got: map[string]app.Config{}}
	_ = a.Register(m)

	ctx, cancel := context.WithCancel(context.Background())
	done := runApp(ctx, a)
	waitRunning(t, a)
	cancel()
	if err := result(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	for _, phase := range []string{"init", "start", "stop"} {
		if m.got[phase] != a.Config() {
			t.Errorf("%s ctx info = %+v, want %+v", phase, m.got[phase], a.Config())
		}
	}
}

func TestMerge(t *testing.T) {
	t.Parallel()

	got := app.Config{Name: "svc", Version: ""}.Merge(app.Config{
		Name: "other", Version: "1.0.0", Environment: "prod", Addr: ":8080", InstanceID: "abc",
	})
	want := app.Config{Name: "svc", Version: "1.0.0", Environment: "prod", Addr: ":8080", InstanceID: "abc"}
	if got != want {
		t.Errorf("Merge = %+v, want %+v", got, want)
	}
}

func TestContext(t *testing.T) {
	t.Parallel()

	if _, ok := app.ConfigFromContext(context.Background()); ok {
		t.Error("ConfigFromContext on empty ctx: ok = true")
	}
	info := app.Config{Name: "svc", InstanceID: "abc"}
	got, ok := app.ConfigFromContext(app.ContextWithConfig(context.Background(), info))
	if !ok || got != info {
		t.Errorf("ConfigFromContext = %+v, %v", got, ok)
	}
}

func TestLogging(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	info := app.Config{Name: "svc", Version: "1.0.0", PodIP: "10.1.2.3", InstanceID: "abc"}
	log := slog.New(slog.NewTextHandler(&buf, nil))
	log.With(info.Attrs()...).Info("hello", "meta", info)

	out := buf.String()
	for _, want := range []string{
		"service=svc", "version=1.0.0", "instance=abc",
		"meta.name=svc", "meta.pod_ip=10.1.2.3", "meta.instance_id=abc",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("log %q missing %q", out, want)
		}
	}
	for _, unwanted := range []string{"env=", "meta.environment", "meta.node"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("log %q has empty field %q", out, unwanted)
		}
	}
}
