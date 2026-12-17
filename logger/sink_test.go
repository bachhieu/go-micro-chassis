package logger_test

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/bachhieu/go-micro-chassis/logger"
)

// secretValuer hides its secret behind LogValue, as a typed value would.
type secretValuer struct{}

func (secretValuer) LogValue() slog.Value { return slog.StringValue("s3cr3t-valuer") }

func newSinkLogger(t *testing.T, cfg logger.Config) (l *slog.Logger, console, sink *bytes.Buffer, remove func()) {
	t.Helper()
	l, console = newLogger(t, cfg)
	sink = &bytes.Buffer{}
	remove, err := logger.AddSink(l, slog.NewJSONHandler(sink, &slog.HandlerOptions{Level: slog.LevelDebug}))
	if err != nil {
		t.Fatal(err)
	}
	return l, console, sink, remove
}

func TestSinkGetsRedactedRecordsWithContextAttrs(t *testing.T) {
	t.Parallel()

	cfg := logger.DefaultConfig()
	cfg.RedactKeys = []string{"otp"}
	cfg.Format, cfg.Context = "console", logger.ContextConfig{} // the console shows no context attrs; the sink gets them all
	l, console, sink, _ := newSinkLogger(t, cfg)

	ctx := logger.WithAttrs(withSpan(t, "4bf92f3577b34da6a3ce929d0e0e4736", "00f067aa0ba902b7"), "request_id", "r-1")
	l.With("api_key", "s3cr3t-with").WithGroup("req").InfoContext(ctx, "login",
		"user", "bob",
		"duration", 2*time.Second,
		"Password", "s3cr3t-pass",
		"otp_code", "s3cr3t-extra",
		"session_token", secretValuer{},
		slog.Group("headers", "Authorization", "Bearer s3cr3t-nested"),
	)
	l.DebugContext(ctx, "below the console level")

	out := sink.String()
	if strings.Contains(out, "s3cr3t") {
		t.Fatalf("secret leaked to the sink: %s", out)
	}
	for _, want := range []string{`"request_id":"r-1"`, `"user":"bob"`, `"duration":"2s"`, `"Password":"[REDACTED]"`, `"otp_code":"[REDACTED]"`,
		`"Authorization":"[REDACTED]"`, `"api_key":"[REDACTED]"`, `"session_token":"[REDACTED]"`} {
		if !strings.Contains(out, want) {
			t.Errorf("sink misses %s: %s", want, out)
		}
	}
	if strings.Contains(out, "trace_id") || strings.Contains(out, "below the console level") {
		t.Errorf("sink got trace_id or a record below the level: %s", out)
	}
	if strings.Contains(console.String(), "request_id") {
		t.Errorf("console got context attrs it is configured to leave out: %s", console)
	}
}

func TestSinkFollowsSamplingAndDerivedLoggers(t *testing.T) {
	t.Parallel()

	cfg := logger.DefaultConfig()
	cfg.Sampling = logger.SamplingConfig{Messages: []string{"http request"}, Every: 10}
	l, buf := newLogger(t, cfg)
	derived := l.With("server", "http-main") // derived before the sink exists

	var sink bytes.Buffer
	remove, err := logger.AddSink(l, slog.NewJSONHandler(&sink, nil))
	if err != nil {
		t.Fatal(err)
	}
	for range 25 {
		derived.Info("http request")
	}
	recs := decode(t, &sink)
	if len(recs) != 3 || len(decode(t, buf)) != 3 {
		t.Fatalf("sink got %d records, console %d; want the 3 sampled of 25 in both", len(recs), len(decode(t, buf)))
	}
	if recs[0]["server"] != "http-main" {
		t.Errorf("sink record misses the With attrs: %v", recs[0])
	}

	remove()
	remove() // idempotent
	sink.Reset()
	for range 10 {
		derived.Info("http request")
	}
	if sink.Len() != 0 {
		t.Errorf("removed sink still gets records: %s", sink.String())
	}
}

func TestAddSinkRejectsOtherLoggers(t *testing.T) {
	t.Parallel()

	_, err := logger.AddSink(slog.New(slog.DiscardHandler), slog.DiscardHandler)
	if !errors.Is(err, logger.ErrNotChassisLogger) {
		t.Fatalf("AddSink = %v, want ErrNotChassisLogger", err)
	}
}
