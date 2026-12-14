package config

import (
	"fmt"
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

// Init loads the package config instance. Call it once in main, before any module reads
// its section. A second call returns ErrAlreadyInitialized.
func Init(opts ...Option) error {
	c, err := New(opts...)
	if err != nil {
		return err
	}

	cfgMu.Lock()
	defer cfgMu.Unlock()
	if cfg != nil {
		return ErrAlreadyInitialized
	}
	cfg = c
	return nil
}

// MustInit is like Init but panics on error. Use it only in main.
func MustInit(opts ...Option) {
	if err := Init(opts...); err != nil {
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

// The Get* functions read the package config instance. Before Init they return the zero
// value, like a key that is not set. A misspelled key also returns the zero
// value; prefer UnmarshalKey, which reports unknown keys.

// Exists reports whether key is set in the package config instance.
func Exists(key string) bool { return get(func(c *Config) bool { return c.Exists(key) }) }

// GetString returns the value at key of the package config instance as a string.
func GetString(key string) string { return get(func(c *Config) string { return c.GetString(key) }) }

// GetInt returns the value at key of the package config instance as an int.
func GetInt(key string) int { return get(func(c *Config) int { return c.GetInt(key) }) }

// GetInt64 returns the value at key of the package config instance as an int64.
func GetInt64(key string) int64 { return get(func(c *Config) int64 { return c.GetInt64(key) }) }

// GetFloat64 returns the value at key of the package config instance as a float64.
func GetFloat64(key string) float64 {
	return get(func(c *Config) float64 { return c.GetFloat64(key) })
}

// GetBool returns the value at key of the package config instance as a bool.
func GetBool(key string) bool { return get(func(c *Config) bool { return c.GetBool(key) }) }

// GetDuration returns the value at key of the package config instance as a time.Duration.
func GetDuration(key string) time.Duration {
	return get(func(c *Config) time.Duration { return c.GetDuration(key) })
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
