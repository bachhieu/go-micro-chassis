package logger_test

import (
	"context"
	"testing"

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

	l, buf := newLogger(t, logger.DefaultConfig())
	ctx := logger.WithTrace(context.Background(), "4bf92f3577b34da6", "00f067aa0ba902b7")
	ctx = logger.WithAttrs(ctx, "request_id", "abc")
	l.InfoContext(ctx, "with trace")
	l.InfoContext(logger.WithTrace(context.Background(), "t1", ""), "no span")

	recs := decode(t, buf)
	if recs[0]["trace_id"] != "4bf92f3577b34da6" || recs[0]["span_id"] != "00f067aa0ba902b7" || recs[0]["request_id"] != "abc" {
		t.Errorf("record = %v", recs[0])
	}
	if _, ok := recs[1]["span_id"]; ok || recs[1]["trace_id"] != "t1" {
		t.Errorf("empty span ID logged: %v", recs[1])
	}
	if tr, sp := logger.TraceFrom(ctx); tr != "4bf92f3577b34da6" || sp != "00f067aa0ba902b7" {
		t.Errorf("TraceFrom = %q, %q", tr, sp)
	}
}
