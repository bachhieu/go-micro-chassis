package config_test

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bachhieu/go-micro-chassis/config"
)

// Tests in this file touch the package config instance, so they do not call t.Parallel.

func TestCfgBeforeInit(t *testing.T) {
	t.Cleanup(config.ReplaceCfg(nil))

	if config.Cfg() != nil {
		t.Fatal("Cfg() != nil before Init")
	}
	cfg := defaultHTTP()
	if err := config.UnmarshalKey("http", &cfg); !errors.Is(err, config.ErrNotInitialized) {
		t.Fatalf("UnmarshalKey error = %v, want ErrNotInitialized", err)
	}
	if config.GetString("http.addr") != "" || config.GetInt("x") != 0 || config.Exists("x") ||
		config.GetDuration("x") != 0 || config.GetBool("x") || config.GetFloat64("x") != 0 ||
		config.GetInt64("x") != 0 || config.GetStringSlice("x") != nil || config.GetStringMap("x") != nil {
		t.Fatal("Get* before Init must return zero values")
	}
	if config.GetInt("x", 5) != 5 || config.GetString("x", "y") != "y" {
		t.Fatal("Get* before Init must return the default")
	}
}

func TestInitOnceAndRead(t *testing.T) {
	t.Cleanup(config.ReplaceCfg(nil))

	err := config.Init(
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
		t.Fatalf("Init: %v", err)
	}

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

func TestInitErrorLeavesCfgUnset(t *testing.T) {
	t.Cleanup(config.ReplaceCfg(nil))

	if err := config.Init(config.WithFile("missing.yaml")); err == nil {
		t.Fatal("Init succeeded with a missing file, want error")
	}
	if config.Cfg() != nil {
		t.Fatal("Cfg() set after failed Init")
	}
}

func TestSecondInitIsIgnoredWithWarning(t *testing.T) {
	t.Cleanup(config.ReplaceCfg(nil))
	prevLog := slog.Default()
	t.Cleanup(func() { slog.SetDefault(prevLog) })
	var logs bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))

	config.MustInit(config.WithOverrides(map[string]any{"app.name": "first"}))
	first := config.Cfg()

	// Different options, even a missing file: ignored, no error, no panic.
	if err := config.Init(config.WithFile("missing.yaml")); err != nil {
		t.Fatalf("second Init error = %v, want nil", err)
	}
	config.MustInit(config.WithOverrides(map[string]any{"app.name": "second"}))

	if config.Cfg() != first || config.GetString("app.name") != "first" {
		t.Fatalf("config changed by a later Init: app.name = %q", config.GetString("app.name"))
	}
	if got := strings.Count(logs.String(), "Init called again"); got != 2 {
		t.Errorf("warnings = %d, want 2; logs: %s", got, logs.String())
	}
}

func TestMustInitPanicsOnError(t *testing.T) {
	t.Cleanup(config.ReplaceCfg(nil))

	defer func() {
		if recover() == nil {
			t.Fatal("MustInit did not panic on a missing file")
		}
	}()
	config.MustInit(config.WithFile("missing.yaml"))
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
	if config.Cfg() != nil {
		t.Fatal("restore did not bring back nil")
	}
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
