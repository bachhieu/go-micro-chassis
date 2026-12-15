package logger_test

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bachhieu/go-micro-chassis/logger"
)

func newConsole(t *testing.T, color bool) (*slog.Logger, *bytes.Buffer) {
	t.Helper()
	cfg := logger.DefaultConfig()
	cfg.Level = "debug"
	cfg.Format = "console"
	var buf bytes.Buffer
	l, closeFn, err := logger.NewSlog(cfg, logger.WithStdout(&buf), logger.WithColor(color))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = closeFn() })
	return l, &buf
}

func TestConsoleColorsPerLevel(t *testing.T) {
	t.Parallel()

	l, buf := newConsole(t, true)
	l.Debug("d")
	l.Info("i")
	l.Warn("w")
	l.Error("e")

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	want := []string{
		"\x1b[90mDEBUG\x1b[0m d",
		"\x1b[34mINFO \x1b[0m i",
		"\x1b[33mWARN \x1b[0m w",
		"\x1b[31mERROR\x1b[0m e",
	}
	if len(lines) != len(want) {
		t.Fatalf("got %d lines: %q", len(lines), buf.String())
	}
	for i, w := range want {
		if !strings.Contains(lines[i], w) {
			t.Errorf("line %d = %q, want it to contain %q", i, lines[i], w)
		}
	}
}

func TestConsoleWithoutColor(t *testing.T) {
	t.Parallel()

	l, buf := newConsole(t, false)
	ctx := logger.WithAttrs(context.Background(), "request_id", "r-1")
	l.With("svc", "api").WithGroup("http").InfoContext(ctx, "order created",
		"path", "/orders", "password", "p@ss", "note", "two words")

	got := buf.String()
	if strings.Contains(got, "\x1b[") {
		t.Fatalf("colors written with color off: %q", got)
	}
	for _, want := range []string{
		"INFO  order created ",
		"svc=api",
		"http.path=/orders",
		"http.password=" + logger.Redacted,
		`http.note="two words"`,
		"http.request_id=r-1",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output %q does not contain %q", got, want)
		}
	}
	if strings.Contains(got, "level=") || strings.Contains(got, "msg=") {
		t.Errorf("built-in keys repeated as attributes: %q", got)
	}
}

func TestConsoleNoAttrs(t *testing.T) {
	t.Parallel()

	l, buf := newConsole(t, false)
	l.Info("bare")
	if got := buf.String(); !strings.HasSuffix(got, "INFO  bare\n") {
		t.Fatalf("output = %q", got)
	}
}

func TestConsoleAutoColorOffForNonTerminal(t *testing.T) {
	t.Parallel()

	cfg := logger.DefaultConfig()
	cfg.Format = "console"
	var buf bytes.Buffer
	l, _, err := logger.NewSlog(cfg, logger.WithStdout(&buf)) // not a terminal
	if err != nil {
		t.Fatal(err)
	}
	l.Info("x")
	if strings.Contains(buf.String(), "\x1b[") {
		t.Fatalf("colors written to a non-terminal: %q", buf.String())
	}
}

func TestConsoleFileHasNoColors(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "app.log")
	cfg := logger.DefaultConfig()
	cfg.Format = "console"
	cfg.File.Enabled = true
	cfg.File.Path = path

	var stdout bytes.Buffer
	l, closeFn, err := logger.NewSlog(cfg, logger.WithStdout(&stdout), logger.WithColor(true))
	if err != nil {
		t.Fatal(err)
	}
	l.Warn("disk low", "free_mb", 12)
	if err := closeFn(); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), "\x1b[33m") {
		t.Errorf("stdout not colored: %q", stdout.String())
	}
	if strings.Contains(string(data), "\x1b[") || !strings.Contains(string(data), `"level":"WARN","msg":"disk low","free_mb":12`) {
		t.Errorf("file = %q, want uncolored JSON (default file format)", data)
	}
}
