package logger_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bachhieu/go-micro-chassis/logger"
)

func TestLoggerInterface(t *testing.T) {
	t.Parallel()

	cfg := logger.DefaultConfig()
	cfg.Level = "debug"
	cfg.AddSource = true
	var buf bytes.Buffer
	l, closeFn, err := logger.New(cfg, logger.WithStdout(&buf))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = closeFn() }()

	ctx := logger.WithAttrs(context.Background(), "request_id", "r1")
	l = l.With("module", "db")
	l.Debug(ctx, "d")
	l.Info(ctx, "i", "k", 1)
	l.Warn(ctx, "w")
	l.Error(ctx, "e", slog.String("err", "boom"))
	if !l.Enabled(ctx, slog.LevelDebug) {
		t.Error("Enabled(debug) = false at debug level")
	}

	recs := decode(t, &buf)
	if len(recs) != 4 {
		t.Fatalf("records = %d, want 4", len(recs))
	}
	for _, r := range recs {
		if r["module"] != "db" || r["request_id"] != "r1" {
			t.Errorf("record %v misses With or context attrs", r)
		}
		src, _ := r["source"].(map[string]any)
		if file, _ := src["file"].(string); !strings.HasSuffix(file, "interface_test.go") {
			t.Errorf("source = %v, want the caller", src)
		}
	}
	if recs[3]["err"] != "boom" {
		t.Errorf("slog.Attr arg lost: %v", recs[3])
	}
}

func TestNopAndStdLog(t *testing.T) {
	t.Parallel()

	logger.Nop().Error(context.Background(), "discarded")

	var buf bytes.Buffer
	l := logger.FromSlog(slog.New(slog.NewJSONHandler(&buf, nil)))
	logger.NewStdLog(l).Print("tls: handshake error")
	var rec map[string]any
	if err := json.Unmarshal(buf.Bytes(), &rec); err != nil {
		t.Fatal(err)
	}
	if rec["level"] != "WARN" || rec["msg"] != "tls: handshake error" {
		t.Errorf("record = %v", rec)
	}
}

func TestContextConfig(t *testing.T) {
	t.Parallel()

	all := []string{"service", "instance", "request_id", "user", "trace_id", "span_id"}
	tests := []struct {
		name   string
		format string
		ctx    logger.ContextConfig
		want   []string // context keys on stdout
	}{
		{name: "console default", format: "console", ctx: logger.DefaultConfig().Context, want: []string{"request_id"}},
		{name: "console nothing", format: "console"},
		{name: "console extend", format: "console", ctx: logger.ContextConfig{Extend: []string{"service", "trace_id"}}, want: []string{"service", "trace_id"}},
		{name: "console all", format: "console", ctx: logger.ContextConfig{Enable: true}, want: all},
		{name: "json", format: "json", want: all},
		{name: "text", format: "text", want: all},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(t.TempDir(), "app.log")
			cfg := logger.DefaultConfig()
			cfg.Format, cfg.Context = tt.format, tt.ctx
			cfg.File.Enabled, cfg.File.Path = true, path
			var stdout bytes.Buffer
			l, closeFn, err := logger.New(cfg, logger.WithStdout(&stdout))
			if err != nil {
				t.Fatal(err)
			}
			ctx := withSpan(t, "4bf92f3577b34da6a3ce929d0e0e4736", "00f067aa0ba902b7")
			ctx = logger.WithAttrs(ctx, "request_id", "r1", "user", "u1")
			l.With("service", "orders", "instance", "i1", "module", "db").Info(ctx, "hello", "version", 7)
			if err := closeFn(); err != nil {
				t.Fatal(err)
			}
			file, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}

			for _, k := range all {
				if got := strings.Contains(stdout.String(), k); got != slices.Contains(tt.want, k) {
					t.Errorf("stdout has %s = %v: %s", k, got, stdout.String())
				}
				if !bytes.Contains(file, []byte(k)) {
					t.Errorf("file misses %s: %s", k, file)
				}
			}
			// What the code logs itself is always shown.
			for _, k := range []string{"module", "version"} {
				if !strings.Contains(stdout.String(), k) {
					t.Errorf("stdout misses %s: %s", k, stdout.String())
				}
			}
		})
	}
}

// Not parallel: it replaces slog.Default.
func TestDefaultWithFollowsSlogDefault(t *testing.T) {
	prev := slog.Default()
	t.Cleanup(func() { slog.SetDefault(prev) })

	var first, second bytes.Buffer
	slog.SetDefault(slog.New(slog.NewJSONHandler(&first, nil)))
	l := logger.Default().With("service", "orders").With("module", "db")
	l.Info(context.Background(), "one")

	slog.SetDefault(slog.New(slog.NewJSONHandler(&second, nil)))
	l.Info(context.Background(), "two")

	for name, buf := range map[string]*bytes.Buffer{"first": &first, "second": &second} {
		recs := decode(t, buf)
		if len(recs) != 1 {
			t.Fatalf("%s handler got %d records, want 1", name, len(recs))
		}
		if recs[0]["service"] != "orders" || recs[0]["module"] != "db" {
			t.Errorf("%s handler record %v misses the With attrs", name, recs[0])
		}
	}
}
