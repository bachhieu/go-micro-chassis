// Tests that need unexported parts of app. The others are in app/test.

package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.uber.org/goleak"

	"github.com/bachhieu/go-micro-chassis/app/apperr"
	"github.com/bachhieu/go-micro-chassis/app/internal/banner"
	"github.com/bachhieu/go-micro-chassis/app/internal/lifecycle"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger"
)

func TestMain(m *testing.M) { goleak.VerifyTestMain(m) }

// fromFile makes New read its sections from a config file with this content.
func fromFile(t *testing.T, yaml string) Option {
	t.Helper()
	file := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(file, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := config.New(config.WithFile(file))
	if err != nil {
		t.Fatal(err)
	}
	return func(o *options) { o.unmarshal = c.UnmarshalKey }
}

// The options win for the identity of the app, the file for the lifecycle.
func TestConfigPrecedence(t *testing.T) {
	t.Parallel()

	a := New(WithLogger(logger.Nop()), WithName("from-option"), WithStartupTimeout(time.Minute),
		fromFile(t, "app:\n  name: from-file\n  version: 1.0.0\n"))
	if a.config.Name != "from-option" || a.config.Version != "1.0.0" {
		t.Errorf("config = %+v", a.config)
	}

	load := func(yaml string, opts ...Option) lifecycle.Config {
		return New(append(opts, WithLogger(logger.Nop()), fromFile(t, yaml))...).Config().Lifecycle
	}
	file := "app:\n  lifecycle:\n    shutdown_timeout: 5s\n    optional_retry:\n      max: 7s\n"
	got := load(file, WithStartupTimeout(time.Minute), WithShutdownTimeout(time.Minute), WithOptionalRetry(2*time.Second, time.Minute))
	if got.StartupTimeout != time.Minute || got.ShutdownTimeout != 5*time.Second {
		t.Errorf("timeouts = %+v", got)
	}
	if want := (lifecycle.Retry{Enabled: true, Initial: 2 * time.Second, Max: 7 * time.Second}); got.OptionalRetry != want {
		t.Errorf("retry = %+v, want %+v", got.OptionalRetry, want)
	}
	if got := load("app:\n  lifecycle:\n    optional_retry:\n      enabled: true\n", WithoutOptionalRetry()); !got.OptionalRetry.Enabled {
		t.Error("optional_retry.enabled in the file must win over WithoutOptionalRetry")
	}
}

func TestRunFailsOnConfigError(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"unknown app key":       "app:\n  unknown_key: orders\n",
		"unknown lifecycle key": "app:\n  lifecycle:\n    unknown_key: 1s\n",
		"invalid timeout":       "app:\n  lifecycle:\n    shutdown_timeout: -5s\n",
	}
	for name, yaml := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := New(WithLogger(logger.Nop()), fromFile(t, yaml))
			_ = a.Register(bannerModule{name: "db"})
			err := a.Run(context.Background())
			if !errors.Is(err, &apperr.Error{Phase: apperr.PhaseValidate, Code: apperr.CodeValidateFailed}) {
				t.Fatalf("Run = %v", err)
			}
			if a.State() != lifecycle.StateFailed || a.Started() {
				t.Errorf("state = %v, started = %v", a.State(), a.Started())
			}
		})
	}
}

func TestOptionsIgnoreInvalidValues(t *testing.T) {
	t.Parallel()

	o := newOptions([]Option{WithStartupTimeout(0), WithShutdownTimeout(-1), WithLogger(nil), WithHealthCacheTTL(-1)})
	if want := lifecycle.DefaultConfig(); o.config.Lifecycle.StartupTimeout != want.StartupTimeout ||
		o.config.Lifecycle.ShutdownTimeout != want.ShutdownTimeout || o.config.Lifecycle.HealthCacheTTL != want.HealthCacheTTL || o.log == nil {
		t.Errorf("options = %+v", o)
	}
}

func TestConfigResolve(t *testing.T) {
	t.Parallel()

	k8sEnv := map[string]string{"POD_NAME": "svc-7d9", "POD_IP": "10.1.2.3", "NODE_NAME": "node-1"}
	host := func() (string, error) { return "host-a", nil }

	tests := map[string]struct {
		opt     Config
		section Config
		env     map[string]string
		want    Config
	}{
		"options win over config": {
			opt:     Config{Name: "from-option"},
			section: Config{Name: "from-config", Version: "1.0.0", InstanceID: "fixed"},
			want:    Config{Name: "from-option", Version: "1.0.0", Hostname: "host-a", InstanceID: "fixed"},
		},
		"config wins over env": {
			section: Config{PodName: "from-config", InstanceID: "fixed"},
			env:     k8sEnv,
			want:    Config{PodName: "from-config", PodIP: "10.1.2.3", Node: "node-1", Hostname: "host-a", InstanceID: "fixed"},
		},
		"instance is the pod name": {
			env:  k8sEnv,
			want: Config{PodName: "svc-7d9", PodIP: "10.1.2.3", Node: "node-1", Hostname: "host-a", InstanceID: "svc-7d9"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := tt.opt.Merge(tt.section).resolve(func(k string) string { return tt.env[k] }, host)
			if got != tt.want {
				t.Errorf("config = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestConfigResolveRandomInstance(t *testing.T) {
	t.Parallel()

	resolve := func() Config {
		return Config{}.resolve(
			func(string) string { return "" },
			func() (string, error) { return "", errors.New("no hostname") })
	}
	a, b := resolve(), resolve()
	if len(a.InstanceID) != 16 || a.InstanceID == b.InstanceID {
		t.Errorf("instance IDs %q, %q: want 16 random hex chars", a.InstanceID, b.InstanceID)
	}
	if a.Hostname != "" {
		t.Errorf("hostname = %q, want empty", a.Hostname)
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

// bannerModule has no background work; failInit makes Init fail.
type bannerModule struct {
	name     string
	failInit bool
}

func (m bannerModule) Name() string { return m.name }

func (m bannerModule) Init(context.Context) error {
	if m.failInit {
		return errors.New("down")
	}
	return nil
}

func (bannerModule) Start(context.Context, func()) error { return nil }
func (bannerModule) Stop(context.Context) error          { return nil }

func TestBannerInfo(t *testing.T) {
	t.Parallel()

	a := New(WithLogger(logger.Nop()), WithName("orders"), WithVersion("2.0.0"))
	_ = a.Register(bannerModule{name: "db"})
	_ = a.RegisterOptional(bannerModule{name: "cache", failInit: true})

	ctx, cancel := context.WithCancel(context.Background())
	var got string
	go func() {
		<-a.Running()
		got = banner.Render(a.bannerInfo(time.Second), false)
		cancel()
	}()
	if err := a.Run(ctx); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"orders", "2.0.0", a.Config().InstanceID, "PID", "GOMAXPROCS", "db", "cache (degraded)", "Started in"} {
		if !strings.Contains(got, want) {
			t.Errorf("banner missing %q:\n%s", want, got)
		}
	}
}
