package logger_test

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/bachhieu/go-micro-chassis/logger"
)

// secretValuer hides its secret behind LogValue, as a typed value would.
type secretValuer struct{}

func (secretValuer) LogValue() slog.Value { return slog.StringValue("s3cr3t-valuer") }

func TestRedactHandlerHidesSensitiveValues(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	l := slog.New(logger.RedactHandler(slog.NewJSONHandler(&buf, nil), []string{"otp"})).
		With("api_key", "s3cr3t-with")
	l.WithGroup("req").Info("login",
		"user", "bob",
		"Password", "s3cr3t-pass",
		"otp_code", "s3cr3t-extra",
		"session_token", secretValuer{},
		slog.Group("headers", "Authorization", "Bearer s3cr3t-nested"),
	)

	out := buf.String()
	if strings.Contains(out, "s3cr3t") {
		t.Fatalf("secret leaked: %s", out)
	}
	for _, want := range []string{`"user":"bob"`, `"Password":"[REDACTED]"`, `"otp_code":"[REDACTED]"`, `"Authorization":"[REDACTED]"`, `"api_key":"[REDACTED]"`} {
		if !strings.Contains(out, want) {
			t.Errorf("output misses %s: %s", want, out)
		}
	}
}
