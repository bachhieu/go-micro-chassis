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
	"time"

	"github.com/bachhieu/go-micro-chassis/app/buildinfo"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger"
)

func TestMain(m *testing.M) { chassistest.VerifyTestMain(m) }

func newLogger(t *testing.T, cfg logger.Config) (*slog.Logger, *bytes.Buffer) {
	t.Helper()
	var buf bytes.Buffer
	l, closeFn, err := logger.NewSlog(cfg, logger.WithStdout(&buf))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = closeFn() })
	return l, &buf
}

func decode(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("invalid JSON line %q: %v", line, err)
		}
		out = append(out, m)
	}
	return out
}

func TestLevelFiltering(t *testing.T) {
	t.Parallel()

	cfg := logger.DefaultConfig()
	cfg.Level = "warn"
	l, buf := newLogger(t, cfg)

	l.Info("dropped")
	l.Warn("kept")

	recs := decode(t, buf)
	if len(recs) != 1 || recs[0]["msg"] != "kept" || recs[0]["level"] != "WARN" {
		t.Fatalf("records = %v, want only the warn record", recs)
	}
}

func TestTextFormat(t *testing.T) {
	t.Parallel()

	cfg := logger.DefaultConfig()
	cfg.Format = "text"
	l, buf := newLogger(t, cfg)

	l.Info("hello", "user", "an")
	if got := buf.String(); !strings.Contains(got, `msg=hello user=an`) {
		t.Fatalf("text output = %q", got)
	}
}

func TestAddSource(t *testing.T) {
	t.Parallel()

	cfg := logger.DefaultConfig()
	cfg.AddSource = true
	l, buf := newLogger(t, cfg)

	l.Info("x")
	if _, ok := decode(t, buf)[0]["source"]; !ok {
		t.Fatal("source missing with AddSource")
	}
}

func TestDurationIsText(t *testing.T) {
	t.Parallel()

	l, buf := newLogger(t, logger.DefaultConfig())
	l.Info("done", "duration", 525*time.Microsecond, slog.Group("retry", "wait", 2*time.Second))
	rec := decode(t, buf)[0]
	if retry, _ := rec["retry"].(map[string]any); rec["duration"] != "525µs" || retry["wait"] != "2s" {
		t.Errorf("record = %v", rec)
	}
}

func TestRedaction(t *testing.T) {
	t.Parallel()

	cfg := logger.DefaultConfig()
	cfg.RedactKeys = []string{" SessionID "}
	l, buf := newLogger(t, cfg)

	l.With("api_key", "k-123").Info("login",
		"user", "an",
		"Password", "p@ss",
		"db_dsn", "postgres://u:p@db",
		"sessionid", "s-1",
		slog.Group("http", "Authorization", "Bearer abc", "X-Api-Key", "k-456", "path", "/login"),
	)

	out := buf.String()
	for _, leaked := range []string{"p@ss", "k-123", "k-456", "postgres://", "s-1", "Bearer abc"} {
		if strings.Contains(out, leaked) {
			t.Errorf("output leaks %q: %s", leaked, out)
		}
	}
	rec := decode(t, buf)[0]
	if rec["user"] != "an" || rec["Password"] != logger.Redacted {
		t.Errorf("record = %v", rec)
	}
	if httpGroup, _ := rec["http"].(map[string]any); httpGroup["path"] != "/login" || httpGroup["Authorization"] != logger.Redacted {
		t.Errorf("http group = %v", rec["http"])
	}
}

func TestContextAttrs(t *testing.T) {
	t.Parallel()

	l, buf := newLogger(t, logger.DefaultConfig())

	ctx := logger.WithAttrs(context.Background(), "request_id", "r-1")
	ctx = logger.WithAttrs(ctx, slog.Int("user_id", 7))
	unchanged := logger.WithAttrs(ctx) // no args: same context

	l.InfoContext(unchanged, "with ctx")
	l.WithGroup("g").InfoContext(ctx, "grouped", "k", "v")
	l.Info("without ctx")

	recs := decode(t, buf)
	if recs[0]["request_id"] != "r-1" || recs[0]["user_id"] != float64(7) {
		t.Errorf("first record missing context attrs: %v", recs[0])
	}
	if g, _ := recs[1]["g"].(map[string]any); g["request_id"] != "r-1" || g["k"] != "v" {
		t.Errorf("grouped record = %v", recs[1])
	}
	if _, ok := recs[2]["request_id"]; ok {
		t.Errorf("record without ctx has request_id: %v", recs[2])
	}
}

func TestRecordAttrWinsOverContextAttr(t *testing.T) {
	t.Parallel()

	l, buf := newLogger(t, logger.DefaultConfig())
	ctx := logger.WithAttrs(context.Background(), "request_id", "from-ctx")
	l.InfoContext(ctx, "x", "request_id", "from-record")

	if n := strings.Count(buf.String(), "request_id"); n != 1 || !strings.Contains(buf.String(), `"request_id":"from-record"`) {
		t.Errorf("record has request_id %d times, want once, from the record: %s", n, buf.String())
	}
}

func TestContextAttrsAreRedacted(t *testing.T) {
	t.Parallel()

	l, buf := newLogger(t, logger.DefaultConfig())
	ctx := logger.WithAttrs(context.Background(), "access_token", "t-1")
	l.InfoContext(ctx, "x")

	if strings.Contains(buf.String(), "t-1") {
		t.Fatalf("context attr leaked: %s", buf.String())
	}
}

func TestFileOutput(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "app.log")
	cfg := logger.DefaultConfig()
	cfg.File.Enabled = true
	cfg.File.Path = path

	var stdout bytes.Buffer
	l, closeFn, err := logger.NewSlog(cfg, logger.WithStdout(&stdout))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	l.Info("to both")
	if err := closeFn(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if err := closeFn(); err != nil {
		t.Fatalf("second close: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read log file: %v", err)
	}
	if !strings.Contains(string(data), "to both") || !strings.Contains(stdout.String(), "to both") {
		t.Fatalf("file = %q, stdout = %q", data, stdout.String())
	}
}

func TestFileLevelAndFormatAreIndependent(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                  string
		stdoutLevel           string
		fileLevel, fileFormat string
		wantStdout, wantFile  []string // messages expected in each output
		wantFileSubstring     string
	}{
		{
			name:        "file keeps more than stdout",
			stdoutLevel: "warn", fileLevel: "debug", fileFormat: "text",
			wantStdout:        []string{"w"},
			wantFile:          []string{"d", "i", "w"},
			wantFileSubstring: "level=DEBUG msg=d",
		},
		{
			name:        "file keeps less than stdout",
			stdoutLevel: "debug", fileLevel: "warn", fileFormat: "json",
			wantStdout:        []string{"d", "i", "w"},
			wantFile:          []string{"w"},
			wantFileSubstring: `"level":"WARN","msg":"w"`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(t.TempDir(), "app.log")
			cfg := logger.DefaultConfig()
			cfg.Level = tt.stdoutLevel
			cfg.File = logger.FileConfig{
				Enabled: true, Path: path, Level: tt.fileLevel, Format: tt.fileFormat,
				MaxSizeMB: 1,
			}
			var stdout bytes.Buffer
			l, closeFn, err := logger.NewSlog(cfg, logger.WithStdout(&stdout))
			if err != nil {
				t.Fatal(err)
			}
			l.Debug("d")
			l.Info("i")
			l.Warn("w")
			if err := closeFn(); err != nil {
				t.Fatal(err)
			}

			var gotStdout []string
			for _, rec := range decode(t, &stdout) {
				gotStdout = append(gotStdout, rec["msg"].(string))
			}
			if strings.Join(gotStdout, ",") != strings.Join(tt.wantStdout, ",") {
				t.Errorf("stdout messages = %v, want %v", gotStdout, tt.wantStdout)
			}

			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimSpace(string(data)), "\n")
			if len(lines) != len(tt.wantFile) || !strings.Contains(string(data), tt.wantFileSubstring) {
				t.Errorf("file = %q, want %d lines containing %q", data, len(tt.wantFile), tt.wantFileSubstring)
			}
		})
	}
}

func TestNewRejectsInvalidConfig(t *testing.T) {
	t.Parallel()

	tests := map[string]func(*logger.Config){
		"file without path": func(c *logger.Config) { c.File.Enabled = true },
		"bad file level": func(c *logger.Config) {
			c.File.Enabled, c.File.Path, c.File.Level = true, "x.log", "loud"
		},
		"bad file format": func(c *logger.Config) {
			c.File.Enabled, c.File.Path, c.File.Format = true, "x.log", "console"
		},
		"bad level":  func(c *logger.Config) { c.Level = "loud" },
		"bad format": func(c *logger.Config) { c.Format = "xml" },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cfg := logger.DefaultConfig()
			mutate(&cfg)
			if _, _, err := logger.NewSlog(cfg); err == nil {
				t.Fatal("New succeeded, want error")
			}
		})
	}
}

// Tests below change slog.Default and the package config instance, so they
// do not run in parallel.

func TestInitReadsConfigAndSetsDefault(t *testing.T) {
	prev := slog.Default()
	t.Cleanup(func() { slog.SetDefault(prev) })

	c, err := config.New(config.WithOverrides(map[string]any{
		"log.level":     "debug",
		"logging.level": "error",
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(config.ReplaceCfg(c))

	tests := []struct {
		name    string
		section []string
		level   slog.Level // lowest enabled level
	}{
		{"default section log", nil, slog.LevelDebug},
		{"explicit section", []string{"logging"}, slog.LevelError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := logger.Init(tt.section...); err != nil {
				t.Fatalf("Init: %v", err)
			}
			defer logger.Close()

			ctx := context.Background()
			if !slog.Default().Enabled(ctx, tt.level) || slog.Default().Enabled(ctx, tt.level-1) {
				t.Errorf("slog.Default not configured from section %v", tt.section)
			}
		})
	}
}

func TestInitErrors(t *testing.T) {
	t.Cleanup(config.ReplaceCfg(nil))
	if err := logger.Init("a", "b"); err == nil {
		t.Fatal("Init with two sections succeeded, want error")
	}

	c, err := config.New(config.WithOverrides(map[string]any{"log.level": "loud"}))
	if err != nil {
		t.Fatal(err)
	}
	config.ReplaceCfg(c)
	if err := logger.Init(); err == nil {
		t.Fatal("Init with invalid level succeeded, want error")
	}

	defer func() {
		if recover() == nil {
			t.Fatal("MustInit did not panic")
		}
	}()
	logger.MustInit()
}

func TestCloseClosesTheFileOfInit(t *testing.T) {
	prev := slog.Default()
	t.Cleanup(func() { slog.SetDefault(prev) })

	dir := t.TempDir()
	c, err := config.New(config.WithOverrides(map[string]any{
		"log.file.enabled": true,
		"log.file.path":    filepath.Join(dir, "app.log"),
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(config.ReplaceCfg(c))

	logger.MustInit()
	logger.Info(context.Background(), "one")
	logger.Close()
	logger.Close()
	logger.Info(context.Background(), "two") // opens the file again
	logger.Close()

	got, err := os.ReadFile(filepath.Join(dir, "app.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(got, []byte("one")) || !bytes.Contains(got, []byte("two")) {
		t.Errorf("log file = %s, want both records", got)
	}
	// Windows refuses to remove an open file.
	if err := os.Remove(filepath.Join(dir, "app.log")); err != nil {
		t.Errorf("file still open after Close: %v", err)
	}
}

func TestInitLoggerCarriesChassisVersionToSinks(t *testing.T) {
	prev := slog.Default()
	t.Cleanup(func() { slog.SetDefault(prev) })
	c, err := config.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(config.ReplaceCfg(c))
	if err := logger.Init(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(logger.Close)

	var sink bytes.Buffer
	remove, err := logger.AddSink(slog.Default(), slog.NewJSONHandler(&sink, nil))
	if err != nil {
		t.Fatalf("AddSink on the Init logger: %v", err)
	}
	t.Cleanup(remove)
	logger.Default().With("module", "db").Info(context.Background(), "ready")

	recs := decode(t, &sink)
	if len(recs) != 1 || recs[0]["chassis"] != buildinfo.Read().Chassis || recs[0]["module"] != "db" {
		t.Fatalf("sink records = %v, want one with chassis %q and module", recs, buildinfo.Read().Chassis)
	}
}
