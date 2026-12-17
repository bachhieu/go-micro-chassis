package config_test

import (
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bachhieu/go-micro-chassis/config"
)

// Tests in this file touch the package config instance, so they do not call t.Parallel.

// writeDefaultFile moves to a new folder that holds config.yaml with this
// content, and makes the next read load the config.
func writeDefaultFile(t *testing.T, yaml string) {
	t.Helper()
	t.Chdir(t.TempDir())
	if err := os.WriteFile("config.yaml", []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(config.ReplaceCfg(nil))
}

func TestFirstReadLoadsDefaultFile(t *testing.T) {
	writeDefaultFile(t, "http:\n  addr: :9090\n  unknown: 1\n")

	cfg := defaultHTTP()
	if err := config.UnmarshalKey("http", &cfg); err != nil || cfg.Addr != ":9090" {
		t.Fatalf("UnmarshalKey = %v, addr %q, want the one of the file", err, cfg.Addr)
	}
	if file, auto := config.AutoLoaded(); !auto || file != "config.yaml" {
		t.Errorf("AutoLoaded = %q %v, want config.yaml true", file, auto)
	}

	if err := os.WriteFile("config.yaml", []byte("http:\n  addr: :1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := config.GetString("http.addr"); got != ":9090" {
		t.Errorf("addr = %q: a later read loaded the file again", got)
	}
}

func TestEnvOverridesTheFile(t *testing.T) {
	writeDefaultFile(t, "http:\n  addr: :9090\n  read_timeout: 2s\nlog:\n  level: info\n")
	t.Setenv("APP_HTTP__ADDR", ":1111")
	t.Setenv("APP_HTTP__HOSTS", "a.example,b.example")
	t.Setenv("APP_LOG", "not a section") // without "__": ignored

	cfg := defaultHTTP()
	if err := config.UnmarshalKey("http", &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Addr != ":1111" || cfg.ReadTimeout != 2*time.Second || len(cfg.Hosts) != 2 {
		t.Errorf("cfg = %+v, want addr and hosts of the environment, read_timeout of the file", cfg)
	}
	if got := config.GetString("log.level"); got != "info" {
		t.Errorf("log.level = %q, want info: APP_LOG replaced the section", got)
	}
}

func TestEnvWithoutFile(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Cleanup(config.ReplaceCfg(nil))
	t.Setenv("APP_HTTP__ADDR", ":1111")
	t.Setenv("APP_POOL__SIZE", "8")

	if got := config.GetString("http.addr"); got != ":1111" || config.GetInt("pool.size") != 8 {
		t.Errorf("http.addr = %q, pool.size = %d, want those of the environment", got, config.GetInt("pool.size"))
	}
}

func TestFirstReadWithoutFile(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Cleanup(config.ReplaceCfg(nil))

	if config.GetString("http.addr") != "" || config.GetInt("x", 5) != 5 || config.Exists("x") {
		t.Error("want an empty config")
	}
	if file, auto := config.AutoLoaded(); !auto || file != "" {
		t.Errorf("AutoLoaded = %q %v, want no file", file, auto)
	}
}

func TestFirstReadOfBrokenFile(t *testing.T) {
	writeDefaultFile(t, "http: [")

	cfg := defaultHTTP()
	if err := config.UnmarshalKey("http", &cfg); err == nil || !strings.Contains(err.Error(), "config.yaml") {
		t.Errorf("UnmarshalKey = %v, want an error that names the file", err)
	}
	defer func() {
		if recover() == nil {
			t.Error("GetString did not panic")
		}
	}()
	config.GetString("http.addr")
}

func TestPackageGetters(t *testing.T) {
	c, err := config.New(
		config.WithOverrides(map[string]any{
			"http.addr":         ":9090",
			"http.read_timeout": "2s",
			"pool.size":         8,
			"pool.ratio":        0.5,
			"pool.big":          int64(1) << 40,
			"debug":             true,
			"hosts":             []string{"a", "b"},
			"labels.team":       "core",
		}),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(config.ReplaceCfg(c))

	cfg := defaultHTTP()
	if err := config.UnmarshalKey("http", &cfg); err != nil {
		t.Fatalf("UnmarshalKey: %v", err)
	}
	if cfg.Addr != ":9090" || cfg.ReadTimeout != 2*time.Second {
		t.Fatalf("cfg = %+v", cfg)
	}

	if config.GetString("http.addr") != ":9090" || config.GetInt("pool.size") != 8 ||
		config.GetInt64("pool.big") != 1<<40 || config.GetFloat64("pool.ratio") != 0.5 ||
		!config.GetBool("debug") || config.GetDuration("http.read_timeout") != 2*time.Second ||
		len(config.GetStringSlice("hosts")) != 2 || config.GetStringMap("labels")["team"] != "core" ||
		!config.Exists("pool.size") {
		t.Fatal("package getters returned unexpected values")
	}
}

func TestReplaceCfgRestores(t *testing.T) {
	t.Cleanup(config.ReplaceCfg(nil))

	first, err := config.New(config.WithOverrides(map[string]any{"name": "first"}))
	if err != nil {
		t.Fatal(err)
	}
	second, err := config.New(config.WithOverrides(map[string]any{"name": "second"}))
	if err != nil {
		t.Fatal(err)
	}

	restoreFirst := config.ReplaceCfg(first)
	restoreSecond := config.ReplaceCfg(second)
	if config.GetString("name") != "second" {
		t.Fatal("ReplaceCfg did not install the new config")
	}
	restoreSecond()
	if config.GetString("name") != "first" {
		t.Fatal("restore did not bring back the previous config")
	}
	restoreFirst()
}

func TestConcurrentReads(t *testing.T) {
	c, err := config.New(config.WithOverrides(map[string]any{"http.addr": ":1"}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(config.ReplaceCfg(c))

	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			cfg := defaultHTTP()
			if err := config.UnmarshalKey("http", &cfg); err != nil {
				t.Error(err)
			}
			_ = config.GetString("http.addr")
		})
	}
	wg.Wait()
}
