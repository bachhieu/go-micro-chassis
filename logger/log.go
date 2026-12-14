package logger

import (
	"context"
	"log/slog"
	"runtime"
	"time"
)

// L returns the logger installed by Init, i.e. slog.Default().
func L() *slog.Logger {
	return slog.Default()
}

// With returns slog.Default() with the given attributes, for a logger that
// a module or request keeps:
//
//	log := logger.With("module", "payment")
//	log.InfoContext(ctx, "charged", "amount", 10)
func With(args ...any) *slog.Logger {
	return slog.Default().With(args...)
}

// Debug logs at debug level with slog.Default().
func Debug(msg string, args ...any) {
	log(context.Background(), slog.LevelDebug, msg, args...)
}

// Info logs at info level with slog.Default().
func Info(msg string, args ...any) {
	log(context.Background(), slog.LevelInfo, msg, args...)
}

// Warn logs at warn level with slog.Default().
func Warn(msg string, args ...any) {
	log(context.Background(), slog.LevelWarn, msg, args...)
}

// Error logs at error level with slog.Default().
func Error(msg string, args ...any) {
	log(context.Background(), slog.LevelError, msg, args...)
}

// DebugContext logs at debug level with slog.Default(). Attributes stored in
// ctx with WithAttrs are added.
func DebugContext(ctx context.Context, msg string, args ...any) {
	log(ctx, slog.LevelDebug, msg, args...)
}

// InfoContext logs at info level with slog.Default() and the attributes of
// ctx.
func InfoContext(ctx context.Context, msg string, args ...any) {
	log(ctx, slog.LevelInfo, msg, args...)
}

// WarnContext logs at warn level with slog.Default() and the attributes of
// ctx.
func WarnContext(ctx context.Context, msg string, args ...any) {
	log(ctx, slog.LevelWarn, msg, args...)
}

// ErrorContext logs at error level with slog.Default() and the attributes of
// ctx.
func ErrorContext(ctx context.Context, msg string, args ...any) {
	log(ctx, slog.LevelError, msg, args...)
}

// Log logs at any level with slog.Default() and the attributes of ctx.
func Log(ctx context.Context, level slog.Level, msg string, args ...any) {
	log(ctx, level, msg, args...)
}

// log builds the record itself so the source (add_source) points at the
// caller of Debug/Info/Warn/Error/Log, not at this package.
func log(ctx context.Context, level slog.Level, msg string, args ...any) { //nolint:contextcheck // Debug/Info/Warn/Error have no ctx by design
	if ctx == nil {
		ctx = context.Background()
	}
	h := slog.Default().Handler()
	if !h.Enabled(ctx, level) {
		return
	}
	var pcs [1]uintptr
	runtime.Callers(3, pcs[:]) // runtime.Callers, log, exported function
	r := slog.NewRecord(time.Now(), level, msg, pcs[0])
	r.Add(args...)
	_ = h.Handle(ctx, r)
}
