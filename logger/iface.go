package logger

import (
	"context"
	stdlog "log"
	"log/slog"
	"runtime"
	"strings"
	"time"
)

// Logger is the logging interface the chassis calls: the app, health checks
// and transports log through it. The default implementation writes with
// log/slog (FromSlog); to use another backend, implement Logger, or wrap a
// slog.Handler of that backend with FromSlog(slog.New(handler)).
//
// Every method takes the context of the work being logged, so attributes
// stored in it (WithAttrs, the OpenTelemetry span) reach the record.
type Logger interface {
	Debug(ctx context.Context, msg string, args ...any)
	Info(ctx context.Context, msg string, args ...any)
	Warn(ctx context.Context, msg string, args ...any)
	Error(ctx context.Context, msg string, args ...any)
	// With returns a Logger that adds args (key-value pairs or slog.Attr)
	// to every record.
	With(args ...any) Logger
	// Enabled reports whether a record at level would be logged, to skip
	// costly work in hot paths.
	Enabled(ctx context.Context, level slog.Level) bool
}

// FromSlog returns a Logger that writes with l. A nil l means the
// slog.Default() of each call.
func FromSlog(l *slog.Logger) Logger { return slogLogger{l: l} }

// Default returns a Logger that writes with slog.Default() at the time of
// each call, so it follows Init.
func Default() Logger { return slogLogger{} }

// Nop returns a Logger that discards everything, for tests.
func Nop() Logger { return slogLogger{l: slog.New(slog.DiscardHandler)} }

type slogLogger struct{ l *slog.Logger }

func (s slogLogger) logger() *slog.Logger {
	if s.l == nil {
		return slog.Default()
	}
	return s.l
}

func (s slogLogger) Debug(ctx context.Context, msg string, args ...any) {
	s.log(ctx, slog.LevelDebug, msg, args)
}

func (s slogLogger) Info(ctx context.Context, msg string, args ...any) {
	s.log(ctx, slog.LevelInfo, msg, args)
}

func (s slogLogger) Warn(ctx context.Context, msg string, args ...any) {
	s.log(ctx, slog.LevelWarn, msg, args)
}

func (s slogLogger) Error(ctx context.Context, msg string, args ...any) {
	s.log(ctx, slog.LevelError, msg, args)
}

func (s slogLogger) With(args ...any) Logger { return slogLogger{l: s.logger().With(args...)} }

func (s slogLogger) Enabled(ctx context.Context, level slog.Level) bool {
	return s.logger().Enabled(ctx, level)
}

// log builds the record itself so the source (add_source) is the caller of
// Debug/Info/Warn/Error, not this file.
func (s slogLogger) log(ctx context.Context, level slog.Level, msg string, args []any) { //nolint:contextcheck // nil ctx from callers falls back to Background
	if ctx == nil {
		ctx = context.Background()
	}
	h := s.logger().Handler()
	if !h.Enabled(ctx, level) {
		return
	}
	var pcs [1]uintptr
	runtime.Callers(3, pcs[:]) // runtime.Callers, log, the level method
	r := slog.NewRecord(time.Now(), level, msg, pcs[0])
	r.Add(args...)
	_ = h.Handle(ctx, r)
}

// NewStdLog returns a *log.Logger that writes each line to l at warn level,
// for APIs that take the standard logger, such as http.Server.ErrorLog.
func NewStdLog(l Logger) *stdlog.Logger {
	return stdlog.New(stdWriter{l}, "", 0)
}

type stdWriter struct{ l Logger }

func (w stdWriter) Write(p []byte) (int, error) {
	w.l.Warn(context.Background(), strings.TrimSuffix(string(p), "\n"))
	return len(p), nil
}
