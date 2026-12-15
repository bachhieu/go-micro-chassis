// Package logger configures the service logger and defines Logger, the one
// API code logs with.
//
// Init builds the logger from config and installs it as slog.Default().
// Code logs through a Logger: the one injected into it (app.WithLogger,
// transport options) or, where none is, logger.Default(), which writes with
// slog.Default().
//
//	config.MustInit(config.WithFile("configs/service.yaml"))
//	close := logger.MustInit("log") // reads the "log" section, sets slog.Default
//	defer close()
//
//	log := logger.Default()
//	ctx = logger.WithAttrs(ctx, "request_id", rid)
//	log.Info(ctx, "order created", "order_id", id) // has request_id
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

	"github.com/bachhieu/go-micro-chassis/app/buildinfo"
	"github.com/bachhieu/go-micro-chassis/config"
)

// DefaultSection is the config section Init reads when no section is given.
const DefaultSection = "log"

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

// New builds a Logger from cfg; see NewSlog.
func New(cfg Config, opts ...Option) (Logger, func() error, error) {
	l, closeFn, err := NewSlog(cfg, opts...)
	if err != nil {
		return nil, nil, err
	}
	return FromSlog(l), closeFn, nil
}

// NewSlog builds a *slog.Logger from cfg. The returned close function
// flushes and closes the log file, if any; call it on shutdown. It is safe
// to call more than once.
//
// Context attributes (WithAttrs, the OpenTelemetry span) always go to the file; the
// console gets them as cfg.Context says.
func NewSlog(cfg Config, opts ...Option) (*slog.Logger, func() error, error) {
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

	r := newRedactor(cfg.RedactKeys)
	redact := r.replaceAttr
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

	sinks := newSinkSet(level, r)
	handlers := multiHandler{&contextHandler{next: h, all: cfg.Context.Enable, keep: cfg.Context.Extend}}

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
		handlers = append(handlers, &contextHandler{next: fileHandler, all: true})
	}
	handlers = append(handlers, &sinkHandler{set: sinks})

	root := &rootHandler{next: newSamplingHandler(handlers, cfg.Sampling), sinks: sinks}
	return slog.New(root), closeFn, nil
}

// Init reads a config section from the package config instance, builds the
// logger and installs it with slog.SetDefault. The section is optional and
// defaults to DefaultSection ("log"):
//
//	logger.Init()          // section "log"
//	logger.Init("logging") // section "logging"
//
// Missing keys fall back to DefaultConfig. Every record carries the chassis
// version (chassis), when the binary has it. The returned function closes
// the log file; defer it in main. Use New for a logger with options.
func Init(section ...string) (closeFn func() error, err error) {
	key, err := sectionKey(section)
	if err != nil {
		return nil, err
	}
	cfg := DefaultConfig()
	if err := config.UnmarshalKey(key, &cfg); err != nil {
		return nil, fmt.Errorf("logger: %w", err)
	}

	l, closeFn, err := NewSlog(cfg)
	if err != nil {
		return nil, err
	}
	if v := buildinfo.Read().Chassis; v != "" {
		l = l.With("chassis", v)
	}
	slog.SetDefault(l)
	return closeFn, nil
}

// MustInit is like Init but panics on error. The returned function closes the
// log file and ignores close errors:
//
//	defer logger.MustInit()()          // section "log"
//	defer logger.MustInit("logging")() // section "logging"
func MustInit(section ...string) (closeFn func()) {
	c, err := Init(section...)
	if err != nil {
		panic(err)
	}
	return func() {
		if err := c(); err != nil && !errors.Is(err, os.ErrClosed) {
			fmt.Fprintf(os.Stderr, "logger: close: %v\n", err)
		}
	}
}

func sectionKey(section []string) (string, error) {
	switch len(section) {
	case 0:
		return DefaultSection, nil
	case 1:
		return section[0], nil
	default:
		return "", fmt.Errorf("logger: Init takes at most one section, got %d", len(section))
	}
}

func parseLevel(s string) (slog.Level, error) {
	var l slog.Level
	if err := l.UnmarshalText([]byte(s)); err != nil {
		return 0, fmt.Errorf("logger: level %q: %w", s, err)
	}
	return l, nil
}
