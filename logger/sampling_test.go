package logger_test

import (
	"context"
	"testing"

	oteltrace "go.opentelemetry.io/otel/trace"

	"github.com/bachhieu/go-micro-chassis/logger"
)

func TestSampling(t *testing.T) {
	t.Parallel()

	cfg := logger.DefaultConfig()
	cfg.Sampling = logger.SamplingConfig{Messages: []string{"http request"}, Every: 10}
	l, buf := newLogger(t, cfg)
	l = l.With("server", "http-main") // the derived logger shares the counter

	for range 25 {
		l.Info("http request")
	}
	l.Error("http request") // errors are always kept
	l.Info("order created") // not sampled

	counts := map[string]int{}
	for _, rec := range decode(t, buf) {
		counts[rec["level"].(string)+" "+rec["msg"].(string)]++
	}
	if counts["INFO http request"] != 3 || counts["ERROR http request"] != 1 || counts["INFO order created"] != 1 {
		t.Errorf("records = %v, want 3 sampled of 25, 1 error, 1 other", counts)
	}
}

func TestSamplingOff(t *testing.T) {
	t.Parallel()

	cfg := logger.DefaultConfig()
	cfg.Sampling = logger.SamplingConfig{Messages: []string{"http request"}, Every: 1}
	l, buf := newLogger(t, cfg)
	for range 5 {
		l.Info("http request")
	}
	if n := len(decode(t, buf)); n != 5 {
		t.Errorf("records = %d, want 5 with every=1", n)
	}
}

func TestTrace(t *testing.T) {
	t.Parallel()

	const traceID, spanID = "4bf92f3577b34da6a3ce929d0e0e4736", "00f067aa0ba902b7"
	l, buf := newLogger(t, logger.DefaultConfig())
	ctx := withSpan(t, traceID, spanID)
	ctx = logger.WithAttrs(ctx, "request_id", "abc")
	l.InfoContext(ctx, "with trace")
	l.InfoContext(context.Background(), "no span")

	recs := decode(t, buf)
	if recs[0]["trace_id"] != traceID || recs[0]["span_id"] != spanID || recs[0]["request_id"] != "abc" {
		t.Errorf("record = %v", recs[0])
	}
	if _, ok := recs[1]["trace_id"]; ok {
		t.Errorf("trace logged without a span: %v", recs[1])
	}
}

// withSpan returns a context carrying a sampled remote OpenTelemetry span.
func withSpan(t *testing.T, traceID, spanID string) context.Context {
	t.Helper()
	tid, err := oteltrace.TraceIDFromHex(traceID)
	if err != nil {
		t.Fatal(err)
	}
	sid, err := oteltrace.SpanIDFromHex(spanID)
	if err != nil {
		t.Fatal(err)
	}
	return oteltrace.ContextWithSpanContext(context.Background(), oteltrace.NewSpanContext(oteltrace.SpanContextConfig{
		TraceID: tid, SpanID: sid, TraceFlags: oteltrace.FlagsSampled, Remote: true,
	}))
}
