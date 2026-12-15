package observability

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	"go.opentelemetry.io/otel/trace"

	"github.com/bachhieu/go-micro-chassis/logger"
)

// memExporter keeps the exported log records in memory.
type memExporter struct {
	mu      sync.Mutex
	records []sdklog.Record // guarded by mu
}

func (e *memExporter) Export(_ context.Context, records []sdklog.Record) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, r := range records {
		e.records = append(e.records, r.Clone())
	}
	return nil
}

func (*memExporter) Shutdown(context.Context) error   { return nil }
func (*memExporter) ForceFlush(context.Context) error { return nil }

func (e *memExporter) all() []sdklog.Record {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]sdklog.Record(nil), e.records...)
}

// TestSlogRecordsReachOTelRedacted sets slog.Default, as logger.Init does:
// it does not run in parallel.
func TestSlogRecordsReachOTelRedacted(t *testing.T) {
	var stdout bytes.Buffer
	logCfg := logger.DefaultConfig()
	logCfg.Format = "json"
	logCfg.RedactKeys = []string{"otp"}
	l, _, err := logger.NewSlog(logCfg, logger.WithStdout(&stdout))
	if err != nil {
		t.Fatal(err)
	}
	prev := slog.Default()
	slog.SetDefault(l)
	t.Cleanup(func() { slog.SetDefault(prev) })

	exp := &memExporter{}
	lp := sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewSimpleProcessor(exp)))
	log := logger.Default().With("api_key", "s3cr3t-with") // derived before the sink exists
	remove, err := bridgeSlog(lp, false)
	if err != nil {
		t.Fatal(err)
	}

	sc := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    trace.TraceID{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16},
		SpanID:     trace.SpanID{1, 2, 3, 4, 5, 6, 7, 8},
		TraceFlags: trace.FlagsSampled,
	})
	ctx := logger.WithAttrs(trace.ContextWithSpanContext(context.Background(), sc), "request_id", "r-1")
	log.Info(ctx, "login", "user", "bob", "password", "s3cr3t-pw", "otp", "s3cr3t-otp",
		slog.Group("headers", "Authorization", "Bearer s3cr3t-nested"))
	log.Debug(ctx, "below the level") // dropped by the logger: not exported either

	remove()
	logger.Default().Info(ctx, "after remove") // stdout only
	if err := lp.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}

	records := exp.all()
	if len(records) != 1 {
		t.Fatalf("exported %d records, want 1", len(records))
	}
	r := records[0]
	if got := r.Body().AsString(); got != "login" {
		t.Errorf("body = %q, want login", got)
	}
	if r.TraceID() != sc.TraceID() || r.SpanID() != sc.SpanID() {
		t.Errorf("trace context = %s/%s, want %s/%s", r.TraceID(), r.SpanID(), sc.TraceID(), sc.SpanID())
	}
	attrs := map[string]string{}
	var exported strings.Builder
	r.WalkAttributes(func(kv attribute.KeyValue) bool {
		attrs[string(kv.Key)] = kv.Value.String()
		if kv.Value.Type() == attribute.MAP {
			for _, m := range kv.Value.AsMap() {
				attrs[string(kv.Key)+"."+string(m.Key)] = m.Value.String()
			}
		}
		exported.WriteString(kv.Value.String())
		return true
	})
	if strings.Contains(exported.String(), "s3cr3t") {
		t.Errorf("secret exported: %v", attrs)
	}
	for key, want := range map[string]string{
		"user":       "bob",
		"request_id": "r-1",
		"password":   logger.Redacted,
		"otp":        logger.Redacted,
		"api_key":    logger.Redacted,

		"headers.Authorization": logger.Redacted,
	} {
		if attrs[key] != want {
			t.Errorf("exported %s = %q, want %q", key, attrs[key], want)
		}
	}

	out := stdout.String()
	if strings.Contains(out, "s3cr3t") {
		t.Errorf("secret on stdout: %s", out)
	}
	for _, want := range []string{`"msg":"login"`, `"trace_id":"` + sc.TraceID().String() + `"`, `"password":"[REDACTED]"`, `"msg":"after remove"`} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout misses %s: %s", want, out)
		}
	}
	if strings.Contains(out, "below the level") {
		t.Errorf("stdout has a debug record: %s", out)
	}
	if _, ok := attrs["trace_id"]; ok {
		t.Errorf("trace_id exported as an attribute; it is the record's trace context: %v", attrs)
	}
}

func TestBridgeNeedsTheChassisLogger(t *testing.T) {
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.DiscardHandler))
	t.Cleanup(func() { slog.SetDefault(prev) })

	if _, err := bridgeSlog(sdklog.NewLoggerProvider(), false); !errors.Is(err, logger.ErrNotChassisLogger) {
		t.Fatalf("bridgeSlog = %v, want ErrNotChassisLogger", err)
	}
}
