package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/knadh/koanf/parsers/json"
	"github.com/knadh/koanf/parsers/yaml"
	"github.com/knadh/koanf/providers/env/v2"
	"github.com/knadh/koanf/providers/rawbytes"
	"github.com/knadh/koanf/v2"
)

// Option configures New.
type Option func(*options)

type options struct {
	defaults     map[string]any
	files        []string
	envPrefix    string
	envSet       bool
	envSections  bool // only variables with "__": those inside a section
	environ      func() []string
	overrides    map[string]any
	allowUnknown bool
	secrets      map[string]SecretProvider
}

// WithDefaults sets the lowest-precedence source: files, the environment and
// overrides all win over it. Get* sees these values; for UnmarshalKey they win
// over the struct's own field values. Keys use dots for nesting, e.g.
// "http.addr".
func WithDefaults(values map[string]any) Option {
	return func(o *options) { o.defaults = mergeMap(o.defaults, values) }
}

// WithFile adds a YAML (.yaml, .yml) or JSON (.json) file. Files are applied
// in the order given; later files override earlier ones. A missing file is an
// error.
func WithFile(path string) Option {
	return func(o *options) { o.files = append(o.files, path) }
}

// WithEnv reads environment variables starting with prefix + "_".
// A double underscore separates nesting levels and matching is
// case-insensitive: with prefix "APP", APP_SQL__MASTER_1__DSN sets
// sql.master_1.dsn.
func WithEnv(prefix string) Option {
	return func(o *options) {
		o.envPrefix = prefix
		o.envSet = true
	}
}

// withProcessEnv is WithEnv for the config of the process. It ignores variables
// without "__": APP_LOG, or the APP_PORT that Kubernetes sets for a Service named
// "app", must not replace a whole section.
func withProcessEnv() Option {
	return func(o *options) {
		WithEnv(envPrefix)(o)
		o.envSections = true
	}
}

// WithEnviron replaces os.Environ as the source of environment variables.
// It is meant for tests.
func WithEnviron(environ func() []string) Option {
	return func(o *options) { o.environ = environ }
}

// WithOverrides sets values that take precedence over every other source.
// Keys use dots for nesting, e.g. "http.addr".
func WithOverrides(values map[string]any) Option {
	return func(o *options) { o.overrides = mergeMap(o.overrides, values) }
}

// WithAllowUnknownKeys disables strict mode. By default UnmarshalKey fails
// when the section holds a key that matches no struct field.
func WithAllowUnknownKeys() Option {
	return func(o *options) { o.allowUnknown = true }
}

func mergeMap(dst, src map[string]any) map[string]any {
	if dst == nil {
		dst = make(map[string]any, len(src))
	}
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func loadFile(k *koanf.Koanf, path string) error {
	var parser koanf.Parser
	switch strings.ToLower(filepath.Ext(path)) {
	case ".yaml", ".yml":
		parser = yaml.Parser()
	case ".json":
		parser = json.Parser()
	default:
		return fmt.Errorf("config: file %q: unsupported format (want .yaml, .yml or .json)", path)
	}

	data, err := os.ReadFile(path) //nolint:gosec // path comes from the service's own code, not user input
	if err != nil {
		return fmt.Errorf("config: read file: %w", err)
	}
	if err := k.Load(rawbytes.Provider(data), parser); err != nil {
		return fmt.Errorf("config: parse file %q: %w", path, err)
	}
	return nil
}

func envProvider(prefix string, sectionsOnly bool, environ func() []string) *env.Env {
	full := strings.ToUpper(prefix) + "_"
	return env.Provider(delim, env.Opt{
		Prefix: full,
		TransformFunc: func(k, v string) (string, any) {
			key := strings.TrimPrefix(k, full)
			if key == "" || sectionsOnly && !strings.Contains(key, envDelim) {
				return "", nil
			}
			key = strings.ReplaceAll(strings.ToLower(key), envDelim, delim)
			return key, v
		},
		EnvironFunc: environ,
	})
}
