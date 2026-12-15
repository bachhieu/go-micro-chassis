package config

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/knadh/koanf/v2"
)

// Secret references
//
// A string value can refer to a secret instead of holding it:
//
//	db:
//	  password: ${env:DB_PASSWORD}
//	  dsn: postgres://app:${file:/run/secrets/db_password}@db:5432/orders
//	vault_token: ${vault:kv/orders#token}
//
// New replaces every ${scheme:ref} after merging all sources, so a value from
// a file, the environment or an override can hold references alike. The
// scheme names a provider: env and file are built in, others are added with
// WithSecretProvider. $${ writes a literal ${. A reference that cannot be
// resolved fails New; the error names the key and the reference, never a
// value.

// SecretTimeout bounds the resolution of one reference.
const SecretTimeout = 10 * time.Second

// ErrSecret means a secret reference could not be resolved.
var ErrSecret = errors.New("config: secret reference")

// SecretProvider resolves the ref part of ${scheme:ref}.
type SecretProvider interface {
	Resolve(ctx context.Context, ref string) (string, error)
}

// SecretProviderFunc adapts a function to SecretProvider.
type SecretProviderFunc func(ctx context.Context, ref string) (string, error)

// Resolve calls f.
func (f SecretProviderFunc) Resolve(ctx context.Context, ref string) (string, error) {
	return f(ctx, ref)
}

// WithSecretProvider resolves ${scheme:ref} with p, e.g. "vault" for a
// Vault client. It replaces a built-in provider of the same scheme.
func WithSecretProvider(scheme string, p SecretProvider) Option {
	return func(o *options) {
		if o.secrets == nil {
			o.secrets = map[string]SecretProvider{}
		}
		o.secrets[scheme] = p
	}
}

// Secret is a config value that must not be printed: fmt, slog and text or
// JSON encoders show [REDACTED]. Use Reveal to read it.
//
//	type DBConfig struct {
//		Password config.Secret `koanf:"password" validate:"required"`
//	}
type Secret string

const redacted = "[REDACTED]"

// Reveal returns the secret value.
func (s Secret) Reveal() string { return string(s) }

// String returns [REDACTED], or "" for an empty secret.
func (s Secret) String() string {
	if s == "" {
		return ""
	}
	return redacted
}

// GoString redacts %#v.
func (s Secret) GoString() string { return fmt.Sprintf("config.Secret(%q)", s.String()) }

// LogValue redacts the secret in slog.
func (s Secret) LogValue() slog.Value { return slog.StringValue(s.String()) }

// MarshalText redacts the secret in encoders.
func (s Secret) MarshalText() ([]byte, error) { return []byte(s.String()), nil }

var errEnvNotSet = errors.New("environment variable not set")

// builtinSecrets returns the env and file providers. env reads environ, the
// same source as WithEnv, or the process environment when it is nil.
func builtinSecrets(environ func() []string) map[string]SecretProvider {
	return map[string]SecretProvider{
		"env": SecretProviderFunc(func(_ context.Context, name string) (string, error) {
			if environ == nil {
				if v, ok := os.LookupEnv(name); ok {
					return v, nil
				}
				return "", errEnvNotSet
			}
			for _, kv := range environ() {
				if k, v, ok := strings.Cut(kv, "="); ok && k == name {
					return v, nil
				}
			}
			return "", errEnvNotSet
		}),
		"file": SecretProviderFunc(func(_ context.Context, path string) (string, error) {
			// The path comes from the service's own config, like WithFile.
			b, err := os.ReadFile(filepath.Clean(path))
			if err != nil {
				return "", fmt.Errorf("read secret file: %w", err)
			}
			return strings.TrimRight(string(b), "\r\n"), nil
		}),
	}
}

// resolveSecrets replaces the references in every string value of k, and in
// the strings of list values.
func resolveSecrets(k *koanf.Koanf, providers map[string]SecretProvider) error {
	r := &resolver{providers: providers, cache: map[string]string{}}
	var errs []error
	all := k.All()
	for _, key := range slices.Sorted(maps.Keys(all)) {
		switch v := all[key].(type) {
		case string:
			out, changed, err := r.expand(v)
			if err != nil {
				errs = append(errs, fmt.Errorf("key %q: %w", key, err))
			} else if changed {
				if err := k.Set(key, out); err != nil {
					return fmt.Errorf("config: set %q: %w", key, err)
				}
			}
		case []any:
			items, changed := slices.Clone(v), false
			for i, item := range v {
				s, ok := item.(string)
				if !ok {
					continue
				}
				out, c, err := r.expand(s)
				if err != nil {
					errs = append(errs, fmt.Errorf("key %q[%d]: %w", key, i, err))
					continue
				}
				items[i], changed = out, changed || c
			}
			if changed {
				if err := k.Set(key, items); err != nil {
					return fmt.Errorf("config: set %q: %w", key, err)
				}
			}
		}
	}
	return errors.Join(errs...)
}

type resolver struct {
	providers map[string]SecretProvider
	cache     map[string]string // reference to value, within one New
}

// expand replaces ${scheme:ref} and $${ in s. changed is false when s holds
// neither, so plain values are left as they are.
func (r *resolver) expand(s string) (out string, changed bool, err error) {
	if !strings.Contains(s, "${") {
		return s, false, nil
	}
	var b strings.Builder
	for {
		i := strings.Index(s, "${")
		if i < 0 {
			b.WriteString(s)
			return b.String(), true, nil
		}
		if i > 0 && s[i-1] == '$' { // $${ is a literal ${
			b.WriteString(s[:i-1])
			b.WriteString("${")
			s = s[i+2:]
			continue
		}
		b.WriteString(s[:i])
		end := strings.IndexByte(s[i:], '}')
		if end < 0 {
			return "", false, fmt.Errorf("%w: unclosed ${", ErrSecret)
		}
		v, err := r.resolve(s[i+2 : i+end])
		if err != nil {
			return "", false, err
		}
		b.WriteString(v)
		s = s[i+end+1:]
	}
}

// resolve returns the value of one "scheme:ref". Errors name the reference,
// never the value.
func (r *resolver) resolve(ref string) (string, error) {
	if v, ok := r.cache[ref]; ok {
		return v, nil
	}
	scheme, name, ok := strings.Cut(ref, ":")
	if !ok || scheme == "" || name == "" {
		return "", fmt.Errorf("%w: ${%s}: want ${scheme:ref}", ErrSecret, ref)
	}
	p := r.providers[scheme]
	if p == nil {
		return "", fmt.Errorf("%w: ${%s}: unknown scheme %q", ErrSecret, ref, scheme)
	}
	ctx, cancel := context.WithTimeout(context.Background(), SecretTimeout)
	defer cancel()
	v, err := p.Resolve(ctx, name)
	if err != nil {
		return "", fmt.Errorf("%w: ${%s}: %w", ErrSecret, ref, err)
	}
	r.cache[ref] = v
	return v, nil
}
