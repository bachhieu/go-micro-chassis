// Package config loads service configuration once and lets every module read
// its own section (ADR 0006).
//
// The process-wide config is loaded by the first read, from the file given by
// --config, else config.yaml when it exists, else it is empty. Environment
// variables override it: APP_LOG__LEVEL=debug sets log.level. main has nothing to
// call.
//
// Each module unmarshals its section into a typed struct whose current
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

	envPrefix = "APP" // of the variables that override the config of the process
)

// Errors returned (wrapped) by this package. Match them with errors.Is.
var (
	// ErrValidation means an unmarshaled section failed validation.
	ErrValidation = errors.New("config validation failed")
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
	auto         bool   // the package instance, loaded by a read (AutoLoaded)
	autoFile     string // the file it was loaded from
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
		if err := k.Load(envProvider(o.envPrefix, o.envSections, o.environ), nil); err != nil {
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
// not set them. A key inside the section that matches no field is ignored in
// the config of the process, and an error in one made by New without
// WithAllowUnknownKeys. The result is validated before *out is
// changed; on error *out is left untouched.
func (c *Config) UnmarshalKey(key string, out any) error {
	return c.unmarshalWithTag(key, tagName, out)
}

// UnmarshalWithTag is UnmarshalKey for a struct of another library: tag is the
// struct tag that names its keys, such as "json". Fields a file cannot set,
// such as functions tagged json:"-", keep their value.
func (c *Config) UnmarshalWithTag(key, tag string, out any) error {
	return c.unmarshalWithTag(key, tag, out)
}

func (c *Config) unmarshalWithTag(key, tag string, out any) error {
	rv := reflect.ValueOf(out)
	if !rv.IsValid() || rv.Kind() != reflect.Pointer || rv.IsNil() || rv.Elem().Kind() != reflect.Struct {
		return fmt.Errorf("config: unmarshal %q: out must be a non-nil pointer to a struct, got %T", key, out)
	}

	section := c.k
	if key != "" {
		section = c.k.Cut(key)
	}
	// The result starts as a copy of *out, the defaults. Put the defaults of
	// the keys the section sets under the section too, so that a nested
	// struct it sets in part keeps the rest. ZeroFields makes the decoder
	// build new maps and slices, so those of *out are never mutated.
	defaults, err := structs.Provider(rv.Elem().Interface(), tag).Read()
	if err != nil {
		return fmt.Errorf("config: unmarshal %q: read defaults: %w", key, err)
	}
	defaults = withoutNilMaps(defaults)
	for name := range defaults {
		if !section.Exists(name) {
			delete(defaults, name)
		}
	}
	merged := koanf.New(delim)
	if err := merged.Load(confmap.Provider(defaults, ""), nil); err != nil {
		return fmt.Errorf("config: unmarshal %q: load defaults: %w", key, err)
	}
	if err := merged.Merge(section); err != nil {
		return fmt.Errorf("config: unmarshal %q: %w", key, err)
	}

	result := reflect.New(rv.Elem().Type())
	result.Elem().Set(rv.Elem())
	if err := merged.UnmarshalWithConf("", result.Interface(), koanf.UnmarshalConf{
		Tag: tag,
		DecoderConfig: &mapstructure.DecoderConfig{
			TagName:          tag,
			Result:           result.Interface(),
			WeaklyTypedInput: true,
			ZeroFields:       true,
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

// withoutNilMaps returns a copy of m, and of the maps in it, without the nil
// ones: koanf panics when it merges the section into a nil map.
func withoutNilMaps(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		if sub, ok := v.(map[string]any); ok {
			if sub == nil {
				continue
			}
			v = withoutNilMaps(sub)
		}
		out[k] = v
	}
	return out
}

// Exists reports whether key is set by any source.
func (c *Config) Exists(key string) bool { return c.k.Exists(key) }

// GetString returns the value at key as a string. If the key is not set it
// returns def, or "" without def. Only the first def counts.
func (c *Config) GetString(key string, def ...string) string {
	if !c.has(key) {
		return first(def)
	}
	return c.k.String(key)
}

// GetInt returns the value at key as an int, or 0 if it is not a number. If the
// key is not set it returns def, or 0 without def.
func (c *Config) GetInt(key string, def ...int) int {
	if !c.has(key) {
		return first(def)
	}
	return c.k.Int(key)
}

// GetInt64 returns the value at key as an int64, or 0 if it is not a number. If
// the key is not set it returns def, or 0 without def.
func (c *Config) GetInt64(key string, def ...int64) int64 {
	if !c.has(key) {
		return first(def)
	}
	return c.k.Int64(key)
}

// GetFloat64 returns the value at key as a float64, or 0 if it is not a number.
// If the key is not set it returns def, or 0 without def.
func (c *Config) GetFloat64(key string, def ...float64) float64 {
	if !c.has(key) {
		return first(def)
	}
	return c.k.Float64(key)
}

// GetBool returns the value at key as a bool, or false if it is not a bool. If
// the key is not set it returns def, or false without def.
func (c *Config) GetBool(key string, def ...bool) bool {
	if !c.has(key) {
		return first(def)
	}
	return c.k.Bool(key)
}

// GetDuration returns the value at key as a time.Duration, parsing strings
// such as "5s", or 0 if it is not a duration. If the key is not set it returns
// def, or 0 without def.
func (c *Config) GetDuration(key string, def ...time.Duration) time.Duration {
	if !c.has(key) {
		return first(def)
	}
	return c.k.Duration(key)
}

// has reports whether key is set.
func (c *Config) has(key string) bool { return c.k.Exists(key) }

// first returns the first of values, or the zero value.
func first[T any](values []T) T {
	if len(values) == 0 {
		var zero T
		return zero
	}
	return values[0]
}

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
