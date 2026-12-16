package logger_test

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/bachhieu/go-micro-chassis/logger"
)

// Not parallel: it replaces the logger of the process.
func TestGlobalLogger(t *testing.T) {
	prev := slog.Default()
	t.Cleanup(func() {
		logger.SetAttrs()
		slog.SetDefault(prev)
	})
	ctx := context.Background()
	newLogger := func(buf *bytes.Buffer) *slog.Logger {
		return slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{AddSource: true, Level: slog.LevelDebug}))
	}

	var first, second bytes.Buffer
	slog.SetDefault(newLogger(&first)) // not through this package
	db := logger.With("module", "db")
	logger.SetAttrs("service", "old")
	logger.SetAttrs("service", "orders")
	logger.Debug(ctx, "m")
	logger.Info(ctx, "m")
	logger.Warn(ctx, "m")
	logger.Error(ctx, "m")
	db.Info(ctx, "m")
	slog.InfoContext(ctx, "m")

	if strings.Contains(first.String(), "old") {
		t.Errorf("SetAttrs kept the previous attributes: %s", first.String())
	}
	recs := decode(t, &first)
	if len(recs) != 6 {
		t.Fatalf("got %d records, want 6", len(recs))
	}
	for i, rec := range recs {
		src, _ := rec["source"].(map[string]any)
		file, _ := src["file"].(string)
		if rec["service"] != "orders" || !strings.HasSuffix(file, "global_test.go") {
			t.Errorf("record %d = %v, want service orders and this file as source", i, rec)
		}
	}
	if recs[4]["module"] != "db" {
		t.Errorf("With record = %v", recs[4])
	}

	logger.SetDefault(newLogger(&second))
	db.Info(ctx, "m")
	if recs := decode(t, &second); len(recs) != 1 || recs[0]["service"] != "orders" || recs[0]["module"] != "db" {
		t.Errorf("records after SetDefault = %v, want the attributes kept", recs)
	}
}
