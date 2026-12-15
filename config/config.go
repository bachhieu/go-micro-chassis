// Package config loads service configuration once and lets every module read
// its own section (ADR 0006).
//
// The process-wide config is initialized once in main:
//
//	config.MustInit(
//	    config.WithFile("configs/service.yaml"),
//	    config.WithEnv("APP"), // APP_HTTP__ADDR=:9090 -> http.addr
//	)
//
// Each module then unmarshals its section into a typed struct whose current
// field values act as defaults:
//
//	cfg := HTTPConfig{Addr: ":8080"}
//	if err := config.UnmarshalKey("http", &cfg); err != nil { ... }
//
// or reads single values with GetString, GetInt, GetDuration and friends.
//
// Precedence is fixed, whatever the order of options:
//
//	struct field values → WithDefaults → files (in order) → environment → overrides
//
// Struct field values only apply to UnmarshalKey; Get* starts at WithDefaults.
//
// Struct fields are mapped with the `koanf` tag and validated with the
// `validate` tag (go-playground/validator), then with the struct's own
// Validate method if it has one.
//
// A string value can refer to a secret, ${env:DB_PASSWORD} or
// ${file:/run/secrets/db}, resolved once by New; see WithSecretProvider and
// Secret.
package config

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"time"

	"github.com/go-viper/mapstructure/v2"
	"github.com/knadh/koanf/providers/confmap"
	"github.com/knadh/koanf/providers/structs"
	"github.com/knadh/koanf/v2"
)

const (
	tagName  = "koanf"
	delim    = "."
	envDelim = "__"
)

// Errors returned (wrapped) by this package. Match them with errors.Is.
var (
	// ErrValidation means an unmarshaled section failed validation.
	ErrValidation = errors.New("config validation failed")
	// ErrNotInitialized means the package config instance is used before Init.
	ErrNotInitialized = errors.New("config not initialized")
)

// Config holds merged configuration values. It is immutable after New and
// safe for concurrent use.
//
// Most code uses the package-level functions, which read the package Config instance set
// by Init. Tests can build their own Config with New, or swap it
// with ReplaceCfg.
type Config struct {
	k            *koanf.Koanf
	allowUnknown bool
}

// New loads every source given by opts and returns the merged config.
func New(opts ...Option) (*Config, error) {
	var o options
	for _, opt := range opts {
		opt(&o)
	}

	k := koanf.New(delim)

	if len(o.defaults) > 0 {
		if err := k.Load(confmap.Provider(o.defaults, delim), nil); err != nil {
			return nil, fmt.Errorf("config: load defaults: %w", err)
		}
	}
	for _, path := range o.files {
		if err := loadFile(k, path); err != nil {
			return nil, err
		}
	}
	if o.envSet {
		if err := k.Load(envProvider(o.envPrefix, o.environ), nil); err != nil {
			return nil, fmt.Errorf("config: load environment: %w", err)
		}
	}
	if len(o.overrides) > 0 {
		if err := k.Load(confmap.Provider(o.overrides, delim), nil); err != nil {
			return nil, fmt.Errorf("config: load overrides: %w", err)
		}
	}

	providers := builtinSecrets(o.environ)
	maps.Copy(providers, o.secrets)
	if err := resolveSecrets(k, providers); err != nil {
		return nil, err
	}

	return &Config{k: k, allowUnknown: o.allowUnknown}, nil
}

// UnmarshalKey decodes the section at key into out, which must be a non-nil
// pointer to a struct. An empty key decodes the whole config.
//
// Fields already set in *out are defaults: they are kept when the section does
// not set them. Unless WithAllowUnknownKeys was given, a key inside the section
// that matches no field is an error. The result is validated before *out is
// changed; on error *out is left untouched.
func (c *Config) UnmarshalKey(key string, out any) error {
	rv := reflect.ValueOf(out)
	if !rv.IsValid() || rv.Kind() != reflect.Pointer || rv.IsNil() || rv.Elem().Kind() != reflect.Struct {
		return fmt.Errorf("config: unmarshal %q: out must be a non-nil pointer to a struct, got %T", key, out)
	}

	// Merge the struct's current values (defaults) under the section, without
	// decoding into *out directly so its maps and slices are never mutated.
	merged := koanf.New(delim)
	if err := merged.Load(structs.Provider(rv.Elem().Interface(), tagName), nil); err != nil {
		return fmt.Errorf("config: unmarshal %q: load defaults: %w", key, err)
	}
	section := c.k
	if key != "" {
		section = c.k.Cut(key)
	}
	if err := merged.Merge(section); err != nil {
		return fmt.Errorf("config: unmarshal %q: %w", key, err)
	}

	result := reflect.New(rv.Elem().Type())
	if err := merged.UnmarshalWithConf("", result.Interface(), koanf.UnmarshalConf{
		Tag: tagName,
		DecoderConfig: &mapstructure.DecoderConfig{
			TagName:          tagName,
			Result:           result.Interface(),
			WeaklyTypedInput: true,
			ErrorUnused:      !c.allowUnknown,
			DecodeHook: mapstructure.ComposeDecodeHookFunc(
				mapstructure.StringToTimeDurationHookFunc(),
				mapstructure.StringToSliceHookFunc(","),
				mapstructure.TextUnmarshallerHookFunc(),
			),
		},
	}); err != nil {
		return fmt.Errorf("config: unmarshal %q: %w", key, err)
	}

	if err := validate(key, result.Interface()); err != nil {
		return err
	}
	rv.Elem().Set(result.Elem())
	return nil
}

// Exists reports whether key is set by any source.
func (c *Config) Exists(key string) bool { return c.k.Exists(key) }

// GetString returns the value at key as a string, or "" if it is not set.
func (c *Config) GetString(key string) string { return c.k.String(key) }

// GetInt returns the value at key as an int, or 0 if it is not set or not a
// number.
func (c *Config) GetInt(key string) int { return c.k.Int(key) }

// GetInt64 returns the value at key as an int64, or 0 if it is not set or not
// a number.
func (c *Config) GetInt64(key string) int64 { return c.k.Int64(key) }

// GetFloat64 returns the value at key as a float64, or 0 if it is not set or
// not a number.
func (c *Config) GetFloat64(key string) float64 { return c.k.Float64(key) }

// GetBool returns the value at key as a bool, or false if it is not set or not
// a bool.
func (c *Config) GetBool(key string) bool { return c.k.Bool(key) }

// GetDuration returns the value at key as a time.Duration, parsing strings
// such as "5s". It returns 0 if the key is not set or not a duration.
func (c *Config) GetDuration(key string) time.Duration { return c.k.Duration(key) }

// GetStringSlice returns the value at key as a []string. A comma-separated
// string (as from an environment variable) is split on commas.
func (c *Config) GetStringSlice(key string) []string {
	if s, ok := c.k.Get(key).(string); ok {
		if s == "" {
			return nil
		}
		parts := strings.Split(s, ",")
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}
		return parts
	}
	return c.k.Strings(key)
}

// GetStringMap returns the value at key as a map[string]string.
func (c *Config) GetStringMap(key string) map[string]string { return c.k.StringMap(key) }

// Keys returns every set key, sorted.
func (c *Config) Keys() []string { return c.k.Keys() }
