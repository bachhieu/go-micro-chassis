package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"testing"

	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/core/chassiserr"
	"github.com/bachhieu/go-micro-chassis/core/metadata"
)

func TestResolveInfo(t *testing.T) {
	t.Parallel()

	k8sEnv := map[string]string{"POD_NAME": "svc-7d9", "POD_IP": "10.1.2.3", "NODE_NAME": "node-1"}
	host := func() (string, error) { return "host-a", nil }
	noConfig := func() (metadata.Info, error) {
		return metadata.Info{}, fmt.Errorf("config: unmarshal: %w", config.ErrNotInitialized)
	}
	boom := errors.New("unknown key")

	tests := map[string]struct {
		opt     metadata.Info
		config  func() (metadata.Info, error)
		env     map[string]string
		want    metadata.Info
		wantErr error
	}{
		"options win over config": {
			opt:    metadata.Info{Name: "from-option"},
			config: func() (metadata.Info, error) { return metadata.Info{Name: "from-config", Version: "1.0.0"}, nil },
			want:   metadata.Info{Name: "from-option", Version: "1.0.0", Hostname: "host-a", InstanceID: "fixed"},
		},
		"config wins over env": {
			config: func() (metadata.Info, error) { return metadata.Info{PodName: "from-config", InstanceID: "fixed"}, nil },
			env:    k8sEnv,
			want:   metadata.Info{PodName: "from-config", PodIP: "10.1.2.3", Node: "node-1", Hostname: "host-a", InstanceID: "fixed"},
		},
		"instance is the pod name": {
			config: noConfig,
			env:    k8sEnv,
			want:   metadata.Info{PodName: "svc-7d9", PodIP: "10.1.2.3", Node: "node-1", Hostname: "host-a", InstanceID: "svc-7d9"},
		},
		"config not initialized is not an error": {
			opt:    metadata.Info{Name: "svc", InstanceID: "fixed"},
			config: noConfig,
			want:   metadata.Info{Name: "svc", Hostname: "host-a", InstanceID: "fixed"},
		},
		"config error is reported": {
			opt:     metadata.Info{InstanceID: "fixed"},
			config:  func() (metadata.Info, error) { return metadata.Info{}, boom },
			want:    metadata.Info{Hostname: "host-a", InstanceID: "fixed"},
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
			got, err := resolveInfo(opt, tt.config, func(k string) string { return tt.env[k] }, host)
			if !errors.Is(err, tt.wantErr) || (tt.wantErr == nil) != (err == nil) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("info = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestResolveInfoRandomInstance(t *testing.T) {
	t.Parallel()

	resolve := func() metadata.Info {
		info, err := resolveInfo(metadata.Info{},
			func() (metadata.Info, error) { return metadata.Info{}, nil },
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
	got map[string]metadata.Info
}

func (m *infoModule) Name() string { return "info" }

func (m *infoModule) record(ctx context.Context, phase string) {
	info, _ := metadata.FromContext(ctx)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.got[phase] = info
}

func (m *infoModule) Init(ctx context.Context) error { m.record(ctx, "init"); return nil }

func (m *infoModule) Start(ctx context.Context, _ func()) error { m.record(ctx, "start"); return nil }

func (m *infoModule) Stop(ctx context.Context) error { m.record(ctx, "stop"); return nil }

func TestModulesGetInfoInContext(t *testing.T) {
	t.Parallel()

	a := newTestApp(WithName("svc"), WithVersion("1.2.3"))
	if a.Info().Name != "svc" || a.Info().Version != "1.2.3" || a.Info().InstanceID == "" {
		t.Fatalf("Info = %+v", a.Info())
	}
	m := &infoModule{got: map[string]metadata.Info{}}
	_ = a.Register(m)

	ctx, cancel := context.WithCancel(context.Background())
	done := runApp(ctx, a)
	waitRunning(t, a)
	cancel()
	if err := result(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	for _, phase := range []string{"init", "start", "stop"} {
		if m.got[phase] != a.Info() {
			t.Errorf("%s ctx info = %+v, want %+v", phase, m.got[phase], a.Info())
		}
	}
}

func TestRunFailsOnMetadataError(t *testing.T) {
	t.Parallel()

	a := New(WithLogger(slog.New(slog.DiscardHandler)))
	boom := errors.New("unknown key")
	a.infoErr = boom
	m := &infoModule{got: map[string]metadata.Info{}}
	_ = a.Register(m)

	err := a.Run(context.Background())
	if !errors.Is(err, boom) || !errors.Is(err, &chassiserr.Error{Phase: chassiserr.PhaseValidate, Code: chassiserr.CodeValidateFailed}) {
		t.Fatalf("Run = %v", err)
	}
	if len(m.got) != 0 {
		t.Errorf("module ran: %v", m.got)
	}
	if a.State() != StateStopped {
		t.Errorf("state = %v, want stopped", a.State())
	}
}
