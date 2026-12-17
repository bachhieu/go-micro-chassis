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

	"github.com/bachhieu/go-micro-chassis/app/internal/banner"
	"github.com/bachhieu/go-micro-chassis/app/internal/bootstrap"
	"github.com/bachhieu/go-micro-chassis/app/internal/lifecycle"
	"github.com/bachhieu/go-micro-chassis/config"
)

func TestMain(m *testing.M) { goleak.VerifyTestMain(m) }

// useConfig makes a file with this content the config of the process until the
// test ends. Tests that call it are not parallel.
func useConfig(t *testing.T, yaml string) {
	t.Helper()
	bootstrap.Run() // once: later calls of New keep the config set here
	file := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(file, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := config.New(config.WithFile(file))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(config.ReplaceCfg(c))
}

func TestInstanceIsShared(t *testing.T) {
	t.Parallel()

	a := Instance()
	if b := Instance(WithName("other")); b != a || b.Config().Name == "other" {
		t.Errorf("a second call returned another App, or applied its options: %+v", b.Config())
	}
}

func TestOptionsWinOverFile(t *testing.T) {
	useConfig(t, `
app:
  name: from-file
  version: 1.0.0
  lifecycle:
    shutdown_timeout: 9s
    health_timeout: 4s
    optional_retry:
      max: 7s
`)
	got := newApp([]Option{WithName("from-option"), WithShutdownTimeout(time.Minute), WithOptionalRetry(2*time.Second, 0)}).Config()
	if got.Name != "from-option" || got.Version != "1.0.0" {
		t.Errorf("config = %+v", got)
	}
	want := lifecycle.DefaultConfig()
	want.ShutdownTimeout = time.Minute
	want.HealthTimeout = 4 * time.Second
	want.OptionalRetry = lifecycle.Retry{Enabled: true, Initial: 2 * time.Second, Max: 7 * time.Second}
	if got.Lifecycle != want {
		t.Errorf("lifecycle = %+v, want %+v", got.Lifecycle, want)
	}
	if newApp([]Option{WithoutOptionalRetry()}).Config().Lifecycle.OptionalRetry.Enabled {
		t.Error("WithoutOptionalRetry did not win over the file")
	}
}

func TestNewPanicsOnInvalidConfig(t *testing.T) {
	tests := map[string]string{
		"unknown app key":       "app:\n  unknown_key: orders\n",
		"unknown lifecycle key": "app:\n  lifecycle:\n    unknown_key: 1s\n",
		"invalid timeout":       "app:\n  lifecycle:\n    shutdown_timeout: -5s\n",
		"drain delay too long":  "app:\n  lifecycle:\n    shutdown_timeout: 5s\n",
	}
	for name, yaml := range tests {
		t.Run(name, func(t *testing.T) {
			useConfig(t, yaml)
			defer func() {
				err, _ := recover().(error)
				if err == nil || !strings.Contains(err.Error(), "app") {
					t.Errorf("New panicked with %v, want the config error", err)
				}
			}()
			newApp(nil)
		})
	}
}

func TestOptionsIgnoreInvalidValues(t *testing.T) {
	t.Parallel()

	cfg := DefaultConfig()
	for _, opt := range []Option{WithStartupTimeout(0), WithShutdownTimeout(-1), WithDrainDelay(-1), WithHealthCacheTTL(-1)} {
		opt(&cfg)
	}
	if cfg != DefaultConfig() {
		t.Errorf("config = %+v, want the defaults", cfg)
	}
}

// Not parallel: it sets env variables.
func TestConfigLoad(t *testing.T) {
	host, err := os.Hostname()
	if err != nil {
		t.Skip(err)
	}
	tests := map[string]struct {
		yaml string
		env  map[string]string
		want Config
	}{
		"file wins over env": {
			"{version: 1.0.0, pod_name: from-config, hostname: host-a, instance_id: fixed}",
			map[string]string{"POD_NAME": "svc-7d9", "POD_IP": "10.1.2.3", "NODE_NAME": "node-1"},
			Config{Version: "1.0.0", PodName: "from-config", PodIP: "10.1.2.3", Node: "node-1", Hostname: "host-a", InstanceID: "fixed"},
		},
		"instance is the pod name": {
			"{version: 1.0.0}",
			map[string]string{"POD_NAME": "svc-7d9"},
			Config{Version: "1.0.0", PodName: "svc-7d9", Hostname: host, InstanceID: "svc-7d9"},
		},
		"K8S_ names": {
			"{version: 1.0.0, hostname: host-a}",
			map[string]string{"K8S_POD_NAME": "svc-7d9", "K8S_POD_IP": "10.1.2.3", "K8S_NODE_IP": "192.168.1.5"},
			Config{Version: "1.0.0", PodName: "svc-7d9", PodIP: "10.1.2.3", Node: "192.168.1.5", Hostname: "host-a", InstanceID: "svc-7d9"},
		},
		"downward API names win": {
			"{version: 1.0.0, hostname: host-a}",
			map[string]string{"POD_NAME": "a", "K8S_POD_NAME": "b"},
			Config{Version: "1.0.0", PodName: "a", Hostname: "host-a", InstanceID: "a"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			useConfig(t, "app: "+tt.yaml+"\n")
			setPodEnv(t, tt.env)
			tt.want.Lifecycle = lifecycle.DefaultConfig()
			var got Config
			if err := got.load(); err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("config = %+v, want %+v", got, tt.want)
			}
		})
	}

	t.Run("random instance", func(t *testing.T) {
		useConfig(t, "app: {}\n")
		setPodEnv(t, nil)
		var a, b Config
		if err := errors.Join(a.load(), b.load()); err != nil {
			t.Fatal(err)
		}
		if len(a.InstanceID) != 16 || a.InstanceID == b.InstanceID {
			t.Errorf("instance IDs %q, %q: want 16 random hex chars", a.InstanceID, b.InstanceID)
		}
	})
}

// setPodEnv sets the pod variables to env until the test ends, and the others
// to empty.
func setPodEnv(t *testing.T, env map[string]string) {
	t.Helper()
	for _, k := range []string{"POD_NAME", "K8S_POD_NAME", "POD_IP", "K8S_POD_IP", "NODE_NAME", "K8S_NODE_NAME", "K8S_NODE_IP"} {
		t.Setenv(k, env[k])
	}
}

// bannerModule has no background work; failInit makes Init fail.
type bannerModule struct {
	name     string
	failInit bool
}

func (m bannerModule) Name() string { return m.name }

func (bannerModule) Category() string               { return "database" }
func (bannerModule) Validate(context.Context) error { return nil }
func (bannerModule) Check(context.Context) error    { return nil }

func (m bannerModule) Init(context.Context) error {
	if m.failInit {
		return errors.New("down")
	}
	return nil
}

func (bannerModule) Start(context.Context, func()) error { return nil }
func (bannerModule) Stop(context.Context) error          { return nil }

// bannerTransport is a module with a listen address.
type bannerTransport struct{ bannerModule }

func (bannerTransport) Addr() string { return "[::]:8090" }

func TestBannerInfo(t *testing.T) {
	t.Parallel()

	a := newApp([]Option{WithName("orders"), WithVersion("2.0.0"), WithDrainDelay(0)})
	_ = a.Register(bannerModule{name: "db"})
	_ = a.RegisterOptional(bannerModule{name: "cache", failInit: true})
	_ = a.Register(bannerTransport{bannerModule{name: "http-main"}})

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
	for _, want := range []string{"orders", "2.0.0", a.Config().InstanceID, "PID", "GOMAXPROCS", "database", "● db   ● cache (degraded)", "http-main   ● :8090", "Ready in 1s"} {
		if !strings.Contains(got, want) {
			t.Errorf("banner missing %q:\n%s", want, got)
		}
	}
}
