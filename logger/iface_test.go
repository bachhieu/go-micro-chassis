package logger_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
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
		if file, _ := src["file"].(string); !strings.HasSuffix(file, "iface_test.go") {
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

	tests := map[string]struct {
		ctx         logger.ContextConfig
		wantConsole []string // context keys on stdout
	}{
		"enabled":         {ctx: logger.ContextConfig{Enable: true}, wantConsole: []string{"request_id", "user", "trace_id", "span_id"}},
		"disabled":        {ctx: logger.ContextConfig{}, wantConsole: nil},
		"disabled+extend": {ctx: logger.ContextConfig{Extend: []string{"request_id", "trace_id"}}, wantConsole: []string{"request_id", "trace_id"}},
	}
	all := []string{"request_id", "user", "trace_id", "span_id"}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(t.TempDir(), "app.log")
			cfg := logger.DefaultConfig()
			cfg.Context = tt.ctx
			cfg.File.Enabled, cfg.File.Path = true, path
			var stdout bytes.Buffer
			l, closeFn, err := logger.New(cfg, logger.WithStdout(&stdout))
			if err != nil {
				t.Fatal(err)
			}
			ctx := withSpan(t, "4bf92f3577b34da6a3ce929d0e0e4736", "00f067aa0ba902b7")
			ctx = logger.WithAttrs(ctx, "request_id", "r1", "user", "u1")
			l.Info(ctx, "hello")
			if err := closeFn(); err != nil {
				t.Fatal(err)
			}

			console := decode(t, &stdout)[0]
			for _, k := range all {
				_, got := console[k]
				want := false
				for _, w := range tt.wantConsole {
					want = want || w == k
				}
				if got != want {
					t.Errorf("console has %s = %v, want %v (%v)", k, got, want, console)
				}
			}

			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var file map[string]any
			if err := json.Unmarshal(bytes.TrimSpace(data), &file); err != nil {
				t.Fatal(err)
			}
			for _, k := range all {
				if _, ok := file[k]; !ok {
					t.Errorf("file misses %s: %v", k, file)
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
