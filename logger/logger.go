// Package logger configures the standard log/slog logger for a service.
//
// It does not wrap slog: after Init, code logs with the slog package directly
// (slog.InfoContext, slog.Default().With, …).
//
//	config.MustInit(config.WithFile("configs/service.yaml"))
//	close := logger.MustInit("log") // reads the "log" section, sets slog.Default
//	defer close()
//
//	ctx = logger.WithAttrs(ctx, "request_id", rid)
//	slog.InfoContext(ctx, "order created", "order_id", id) // has request_id
//
// Logs always go to stdout as json, text or console (colored levels when
// stdout is a terminal); a rotating file can be added.
// Values of sensitive keys (password, token, secret, …) are replaced with
// "[REDACTED]".
package logger

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"

	"gopkg.in/natefinch/lumberjack.v2"

	"github.com/bachhieu/go-micro-chassis/config"
)

// Option configures New.
type Option func(*options)

type options struct {
	stdout io.Writer
	color  *bool
}

// WithStdout replaces os.Stdout as the console output. It is meant for tests.
func WithStdout(w io.Writer) Option {
	return func(o *options) { o.stdout = w }
}

// WithColor forces colors in the console format on or off. By default colors
// are on only when stdout is a terminal and NO_COLOR is not set.
func WithColor(on bool) Option {
	return func(o *options) { o.color = &on }
}

// New builds a logger from cfg. The returned close function flushes and
// closes the log file, if any; call it on shutdown. It is safe to call more
// than once.
func New(cfg Config, opts ...Option) (*slog.Logger, func() error, error) {
	o := options{stdout: os.Stdout}
	for _, opt := range opts {
		opt(&o)
	}

	if err := cfg.Validate(); err != nil {
		return nil, nil, fmt.Errorf("logger: %w", err)
	}

	level, err := parseLevel(cfg.Level)
	if err != nil {
		return nil, nil, err
	}

	redact := newRedactor(cfg.RedactKeys).replaceAttr
	handlerOpts := &slog.HandlerOptions{
		Level:       level,
		AddSource:   cfg.AddSource,
		ReplaceAttr: redact,
	}

	var h slog.Handler
	switch cfg.Format {
	case "json":
		h = slog.NewJSONHandler(o.stdout, handlerOpts)
	case "text":
		h = slog.NewTextHandler(o.stdout, handlerOpts)
	case "console":
		color := isTerminal(o.stdout)
		if o.color != nil {
			color = *o.color
		}
		h = newConsoleHandler(o.stdout, color, handlerOpts)
	default:
		return nil, nil, fmt.Errorf("logger: format %q: want json, text or console", cfg.Format)
	}

	closeFn := func() error { return nil }
	if cfg.File.Enabled {
		fileLevel, err := parseLevel(cfg.File.Level)
		if err != nil {
			return nil, nil, fmt.Errorf("logger: file: %w", err)
		}
		fileOpts := &slog.HandlerOptions{
			Level:       fileLevel,
			AddSource:   cfg.AddSource,
			ReplaceAttr: redact,
		}

		file := &lumberjack.Logger{
			Filename:   cfg.File.Path,
			MaxSize:    cfg.File.MaxSizeMB,
			MaxBackups: cfg.File.MaxBackups,
			MaxAge:     cfg.File.MaxAgeDays,
			Compress:   cfg.File.Compress,
		}
		var fileHandler slog.Handler
		switch cfg.File.Format {
		case "json":
			fileHandler = slog.NewJSONHandler(file, fileOpts)
		case "text":
			fileHandler = slog.NewTextHandler(file, fileOpts)
		default:
			return nil, nil, fmt.Errorf("logger: file: format %q: want json or text", cfg.File.Format)
		}
		closeFn = file.Close
		h = multiHandler{h, fileHandler}
	}

	return slog.New(&contextHandler{next: h}), closeFn, nil
}

// Init reads the config section (usually "log") from the package config
// instance, builds the logger and installs it with slog.SetDefault. Missing
// keys fall back to DefaultConfig. The returned function closes the log file;
// defer it in main.
func Init(section string, opts ...Option) (closeFn func() error, err error) {
	cfg := DefaultConfig()
	if err := config.UnmarshalKey(section, &cfg); err != nil {
		return nil, fmt.Errorf("logger: %w", err)
	}

	l, closeFn, err := New(cfg, opts...)
	if err != nil {
		return nil, err
	}
	slog.SetDefault(l)
	return closeFn, nil
}

// MustInit is like Init but panics on error. The returned function closes the
// log file and ignores close errors; use it as `defer logger.MustInit("log")()`.
func MustInit(section string, opts ...Option) (closeFn func()) {
	c, err := Init(section, opts...)
	if err != nil {
		panic(err)
	}
	return func() {
		if err := c(); err != nil && !errors.Is(err, os.ErrClosed) {
			fmt.Fprintf(os.Stderr, "logger: close: %v\n", err)
		}
	}
}

func parseLevel(s string) (slog.Level, error) {
	var l slog.Level
	if err := l.UnmarshalText([]byte(s)); err != nil {
		return 0, fmt.Errorf("logger: level %q: %w", s, err)
	}
	return l, nil
}
