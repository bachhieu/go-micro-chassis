package config

import (
	"fmt"
	"log/slog"
	"sync"
	"time"
)

// cfg is the package config instance, the only package-level state in this
// package
// (ADR 0006, same exception as the client managers of ADR 0003).
var (
	cfgMu sync.RWMutex
	cfg   *Config
)

// Init loads the package config instance. Call it in main, before any module
// reads its section.
//
// Only the first successful call loads the config: later calls do nothing,
// return nil and log a warning, so the config never changes after modules
// have read it. Use ReplaceCfg in tests to swap it.
func Init(opts ...Option) error {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	if cfg != nil {
		slog.Warn("config: Init called again, ignored; the config loaded first is kept")
		return nil
	}

	c, err := New(opts...)
	if err != nil {
		return err
	}
	c.allowUnknown = true // allow unknown keys in the config file, for forward compatibility
	cfg = c
	return nil
}

// MustInit is like Init but panics on error. Use it only in main.
func MustInit(opts ...Option) {
	if err := Init(opts...); err != nil {
		slog.Error("config: MustInit failed", "error", err)
		panic(err)
	}
}

// Cfg returns the package config instance, or nil before Init.
func Cfg() *Config {
	cfgMu.RLock()
	defer cfgMu.RUnlock()
	return cfg
}

// ReplaceCfg sets c as the package config instance, even if Init already ran, and
// returns a function that restores the previous one. It is meant for tests:
//
//	t.Cleanup(config.ReplaceCfg(c))
//
// Tests that replace the package config instance must not run in parallel with each
// other.
func ReplaceCfg(c *Config) (restore func()) {
	cfgMu.Lock()
	prev := cfg
	cfg = c
	cfgMu.Unlock()

	return func() {
		cfgMu.Lock()
		cfg = prev
		cfgMu.Unlock()
	}
}

// UnmarshalKey decodes the section at key of the package config instance into out.
// See Config.UnmarshalKey.
func UnmarshalKey(key string, out any) error {
	c := Cfg()
	if c == nil {
		return fmt.Errorf("config: unmarshal %q: %w", key, ErrNotInitialized)
	}
	return c.UnmarshalKey(key, out)
}

// UnmarshalWithTag decodes the section at key of the package config instance
// into out, a struct whose keys are named by tag. See Config.UnmarshalWithTag.
func UnmarshalWithTag(key, tag string, out any) error {
	c := Cfg()
	if c == nil {
		return fmt.Errorf("config: unmarshal %q: %w", key, ErrNotInitialized)
	}
	return c.UnmarshalWithTag(key, tag, out)
}

// The Get* functions read the package config instance. Before Init every key
// is not set. A key that is not set gives def, or the zero value without def;
// so does a misspelled key: prefer UnmarshalKey, which validates the section.

// Exists reports whether key is set in the package config instance.
func Exists(key string) bool { return get(func(c *Config) bool { return c.Exists(key) }) }

// GetString returns the value at key of the package config instance as a string.
func GetString(key string, def ...string) string { return Cfg().GetString(key, def...) }

// GetInt returns the value at key of the package config instance as an int.
func GetInt(key string, def ...int) int { return Cfg().GetInt(key, def...) }

// GetInt64 returns the value at key of the package config instance as an int64.
func GetInt64(key string, def ...int64) int64 { return Cfg().GetInt64(key, def...) }

// GetFloat64 returns the value at key of the package config instance as a float64.
func GetFloat64(key string, def ...float64) float64 { return Cfg().GetFloat64(key, def...) }

// GetBool returns the value at key of the package config instance as a bool.
func GetBool(key string, def ...bool) bool { return Cfg().GetBool(key, def...) }

// GetDuration returns the value at key of the package config instance as a time.Duration.
func GetDuration(key string, def ...time.Duration) time.Duration {
	return Cfg().GetDuration(key, def...)
}

// GetStringSlice returns the value at key of the package config instance as a []string.
func GetStringSlice(key string) []string {
	return get(func(c *Config) []string { return c.GetStringSlice(key) })
}

// GetStringMap returns the value at key of the package config instance as a map[string]string.
func GetStringMap(key string) map[string]string {
	return get(func(c *Config) map[string]string { return c.GetStringMap(key) })
}

func get[T any](fn func(*Config) T) T {
	c := Cfg()
	if c == nil {
		var zero T
		return zero
	}
	return fn(c)
}
