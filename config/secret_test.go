package config_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bachhieu/go-micro-chassis/config"
)

const password = "s3cr3t-p@ss"

func TestSecretReferencesResolve(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "api_key")
	if err := os.WriteFile(file, []byte("key-123\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	vault := config.SecretProviderFunc(func(_ context.Context, ref string) (string, error) {
		if ref != "kv/orders#token" {
			return "", fmt.Errorf("no secret at %s", ref)
		}
		return "vault-token", nil
	})

	tests := []struct {
		name  string
		value any
		want  any
	}{
		{name: "env", value: "${env:DB_PASSWORD}", want: password},
		{name: "file trims the trailing newline", value: "${file:" + file + "}", want: "key-123"},
		{name: "custom provider", value: "${vault:kv/orders#token}", want: "vault-token"},
		{name: "embedded", value: "postgres://app:${env:DB_PASSWORD}@db:5432/orders", want: "postgres://app:" + password + "@db:5432/orders"},
		{name: "two references", value: "${env:DB_PASSWORD}/${vault:kv/orders#token}", want: password + "/vault-token"},
		{name: "escaped", value: "price: $${env:DB_PASSWORD}", want: "price: ${env:DB_PASSWORD}"},
		{name: "plain value untouched", value: "$HOME and {braces}", want: "$HOME and {braces}"},
		{name: "list items", value: []any{"${env:DB_PASSWORD}", 3}, want: []string{password, "3"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, err := config.New(
				config.WithOverrides(map[string]any{"db": map[string]any{"value": tt.value}}),
				environ("DB_PASSWORD="+password),
				config.WithSecretProvider("vault", vault),
			)
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			var got any = c.GetString("db.value")
			if _, ok := tt.want.([]string); ok {
				got = c.GetStringSlice("db.value")
			}
			if fmt.Sprint(got) != fmt.Sprint(tt.want) {
				t.Errorf("db.value = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestSecretReferenceFromFileAndEnv(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "service.yaml")
	yaml := "db:\n  password: ${env:DB_PASSWORD}\n"
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := config.New(config.WithFile(path), config.WithEnv("APP"),
		environ("DB_PASSWORD="+password, "APP_DB__USER=${env:DB_USER}", "DB_USER=orders"))
	if err != nil {
		t.Fatal(err)
	}

	var db struct {
		User     string        `koanf:"user"`
		Password config.Secret `koanf:"password" validate:"required"`
	}
	if err := c.UnmarshalKey("db", &db); err != nil {
		t.Fatal(err)
	}
	if db.User != "orders" || db.Password.Reveal() != password {
		t.Errorf("db = %q / %q, want orders / the password", db.User, db.Password.Reveal())
	}
}

func TestSecretReferenceErrorsNeverShowValues(t *testing.T) {
	t.Parallel()

	failing := config.SecretProviderFunc(func(context.Context, string) (string, error) {
		return "", errors.New("permission denied")
	})
	tests := []struct {
		name, value, wantInErr string
	}{
		{name: "env not set", value: "${env:MISSING}", wantInErr: "${env:MISSING}: environment variable not set"},
		{name: "missing file", value: "${file:/no/such/secret}", wantInErr: "${file:/no/such/secret}"},
		{name: "unknown scheme", value: "${aws:db}", wantInErr: `unknown scheme "aws"`},
		{name: "no scheme", value: "${DB_PASSWORD}", wantInErr: "want ${scheme:ref}"},
		{name: "unclosed", value: "pre ${env:DB_PASSWORD", wantInErr: "unclosed"},
		{name: "provider error", value: "${vault:kv/x}", wantInErr: "permission denied"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := config.New(
				config.WithOverrides(map[string]any{"db": map[string]any{"ok": "${env:DB_PASSWORD}", "bad": tt.value}}),
				environ("DB_PASSWORD="+password),
				config.WithSecretProvider("vault", failing),
			)
			if !errors.Is(err, config.ErrSecret) {
				t.Fatalf("New = %v, want ErrSecret", err)
			}
			if msg := err.Error(); !strings.Contains(msg, `"db.bad"`) || !strings.Contains(msg, tt.wantInErr) || strings.Contains(msg, password) {
				t.Errorf("error = %q, want the key and %q, never the value", msg, tt.wantInErr)
			}
		})
	}
}

func TestSecretIsRedacted(t *testing.T) {
	t.Parallel()

	s := config.Secret(password)
	var logged bytes.Buffer
	slog.New(slog.NewTextHandler(&logged, nil)).Info("connect", "password", s)
	encoded, err := json.Marshal(struct{ Password config.Secret }{s})
	if err != nil {
		t.Fatal(err)
	}

	for _, out := range []string{
		fmt.Sprint(s), fmt.Sprintf("%v %s %q %+v %#v", s, s, s, s, s),
		fmt.Sprintf("%+v", struct{ Password config.Secret }{s}),
		logged.String(), string(encoded),
	} {
		if strings.Contains(out, password) || !strings.Contains(out, "[REDACTED]") {
			t.Errorf("output %q shows the secret or no [REDACTED]", out)
		}
	}
	if s.Reveal() != password {
		t.Error("Reveal does not return the value")
	}
	if config.Secret("").String() != "" {
		t.Error("an empty secret should print as empty")
	}
}
