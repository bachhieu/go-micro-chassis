package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/bachhieu/go-micro-chassis/app/apperr"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger"
)

func TestResolveConfig(t *testing.T) {
	t.Parallel()

	k8sEnv := map[string]string{"POD_NAME": "svc-7d9", "POD_IP": "10.1.2.3", "NODE_NAME": "node-1"}
	host := func() (string, error) { return "host-a", nil }
	noConfig := func() (Config, error) {
		return Config{}, fmt.Errorf("config: unmarshal: %w", config.ErrNotInitialized)
	}
	boom := errors.New("unknown key")

	tests := map[string]struct {
		opt     Config
		config  func() (Config, error)
		env     map[string]string
		want    Config
		wantErr error
	}{
		"options win over config": {
			opt:    Config{Name: "from-option"},
			config: func() (Config, error) { return Config{Name: "from-config", Version: "1.0.0"}, nil },
			want:   Config{Name: "from-option", Version: "1.0.0", Hostname: "host-a", InstanceID: "fixed"},
		},
		"config wins over env": {
			config: func() (Config, error) { return Config{PodName: "from-config", InstanceID: "fixed"}, nil },
			env:    k8sEnv,
			want:   Config{PodName: "from-config", PodIP: "10.1.2.3", Node: "node-1", Hostname: "host-a", InstanceID: "fixed"},
		},
		"instance is the pod name": {
			config: noConfig,
			env:    k8sEnv,
			want:   Config{PodName: "svc-7d9", PodIP: "10.1.2.3", Node: "node-1", Hostname: "host-a", InstanceID: "svc-7d9"},
		},
		"config not initialized is not an error": {
			opt:    Config{Name: "svc", InstanceID: "fixed"},
			config: noConfig,
			want:   Config{Name: "svc", Hostname: "host-a", InstanceID: "fixed"},
		},
		"config error is reported": {
			opt:     Config{InstanceID: "fixed"},
			config:  func() (Config, error) { return Config{}, boom },
			want:    Config{Hostname: "host-a", InstanceID: "fixed"},
			wantErr: boom,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			opt := tt.opt
			if opt.InstanceID == "" && tt.want.InstanceID == "fixed" {
				opt.InstanceID = "fixed"
			}
			got, err := resolveConfig(opt, tt.config, func(k string) string { return tt.env[k] }, host)
			if !errors.Is(err, tt.wantErr) || (tt.wantErr == nil) != (err == nil) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("info = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestResolveConfigRandomInstance(t *testing.T) {
	t.Parallel()

	resolve := func() Config {
		info, err := resolveConfig(Config{},
			func() (Config, error) { return Config{}, nil },
			func(string) string { return "" },
			func() (string, error) { return "", errors.New("no hostname") })
		if err != nil {
			t.Fatal(err)
		}
		return info
	}
	a, b := resolve(), resolve()
	if len(a.InstanceID) != 16 || a.InstanceID == b.InstanceID {
		t.Errorf("instance IDs %q, %q: want 16 random hex chars", a.InstanceID, b.InstanceID)
	}
	if a.Hostname != "" {
		t.Errorf("hostname = %q, want empty", a.Hostname)
	}
}

// infoModule records the metadata found in the context of each phase.
type infoModule struct {
	mu  sync.Mutex
	got map[string]Config
}

func (m *infoModule) Name() string { return "info" }

func (m *infoModule) record(ctx context.Context, phase string) {
	info, _ := ConfigFromContext(ctx)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.got[phase] = info
}

func (m *infoModule) Init(ctx context.Context) error { m.record(ctx, "init"); return nil }

func (m *infoModule) Start(ctx context.Context, _ func()) error { m.record(ctx, "start"); return nil }

func (m *infoModule) Stop(ctx context.Context) error { m.record(ctx, "stop"); return nil }

func TestModulesGetConfigInContext(t *testing.T) {
	t.Parallel()

	a := newTestApp(WithName("svc"), WithVersion("1.2.3"))
	if a.Config().Name != "svc" || a.Config().Version != "1.2.3" || a.Config().InstanceID == "" {
		t.Fatalf("Config = %+v", a.Config())
	}
	m := &infoModule{got: map[string]Config{}}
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

func TestRunFailsOnMetadataError(t *testing.T) {
	t.Parallel()

	a := New(WithLogger(logger.Nop()))
	boom := errors.New("unknown key")
	a.cfgErr = boom
	m := &infoModule{got: map[string]Config{}}
	_ = a.Register(m)

	err := a.Run(context.Background())
	if !errors.Is(err, boom) || !errors.Is(err, &apperr.Error{Phase: apperr.PhaseValidate, Code: apperr.CodeValidateFailed}) {
		t.Fatalf("Run = %v", err)
	}
	if len(m.got) != 0 {
		t.Errorf("module ran: %v", m.got)
	}
	if a.State() != StateFailed {
		t.Errorf("state = %v, want failed", a.State())
	}
}

func TestMerge(t *testing.T) {
	t.Parallel()

	got := Config{Name: "svc", Version: ""}.Merge(Config{
		Name: "other", Version: "1.0.0", Environment: "prod", Addr: ":8080", InstanceID: "abc",
	})
	want := Config{Name: "svc", Version: "1.0.0", Environment: "prod", Addr: ":8080", InstanceID: "abc"}
	if got != want {
		t.Errorf("Merge = %+v, want %+v", got, want)
	}
}

func TestFromEnv(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		env  map[string]string
		want Config
	}{
		"empty": {nil, Config{}},
		"downward API names": {
			map[string]string{"POD_NAME": "svc-7d9", "POD_IP": "10.1.2.3", "NODE_NAME": "node-1"},
			Config{PodName: "svc-7d9", PodIP: "10.1.2.3", Node: "node-1"},
		},
		"K8S_ names": {
			map[string]string{"K8S_POD_NAME": "svc-7d9", "K8S_POD_IP": "10.1.2.3", "K8S_NODE_IP": "192.168.1.5"},
			Config{PodName: "svc-7d9", PodIP: "10.1.2.3", Node: "192.168.1.5"},
		},
		"downward API names win": {
			map[string]string{"POD_NAME": "a", "K8S_POD_NAME": "b"},
			Config{PodName: "a"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := configFromEnv(func(k string) string { return tt.env[k] }); got != tt.want {
				t.Errorf("configFromEnv = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestContext(t *testing.T) {
	t.Parallel()

	if _, ok := ConfigFromContext(context.Background()); ok {
		t.Error("ConfigFromContext on empty ctx: ok = true")
	}
	info := Config{Name: "svc", InstanceID: "abc"}
	got, ok := ConfigFromContext(ContextWithConfig(context.Background(), info))
	if !ok || got != info {
		t.Errorf("ConfigFromContext = %+v, %v", got, ok)
	}
}

func TestLogging(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	info := Config{Name: "svc", Version: "1.0.0", PodIP: "10.1.2.3", InstanceID: "abc"}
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
