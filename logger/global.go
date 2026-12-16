package logger

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"sync"
)

// global is what SetDefault and SetAttrs made slog.Default() from.
var global struct {
	mu        sync.Mutex
	base      *slog.Logger // without attrs
	installed *slog.Logger // base with attrs, nil before the first call
	attrs     []any
	close     func() error // log file of the last Init, nil without one
}

// SetDefault makes l the logger of the process: the package functions,
// Default and slog.Default() write with it. It keeps the attributes of
// SetAttrs. Init calls it, and app.Instance may call Init: to use another backend
// call SetDefault(slog.New(handler)) after app.Instance.
func SetDefault(l *slog.Logger) {
	global.mu.Lock()
	defer global.mu.Unlock()
	global.base = l
	install()
}

// SetAttrs sets the attributes that every record of the process carries,
// in place of those of the previous call. app.Instance sets the service, version,
// env and instance of the app.
func SetAttrs(args ...any) {
	global.mu.Lock()
	defer global.mu.Unlock()
	if l := slog.Default(); l != global.installed {
		global.base = l // set with slog.SetDefault
	}
	global.attrs = args
	install()
}

// Close flushes and closes the log file that Init opened, if any. The app
// calls it once it has stopped. Calling it again is safe, and a record logged
// later opens the file again. A failure is only written to stderr: nothing
// can be logged at this point.
func Close() {
	global.mu.Lock()
	defer global.mu.Unlock()
	if global.close == nil {
		return
	}
	if err := global.close(); err != nil {
		fmt.Fprintf(os.Stderr, "logger: close: %v\n", err)
	}
}

func install() {
	global.installed = global.base.With(global.attrs...)
	slog.SetDefault(global.installed)
}

// Debug logs with the logger of the process.
func Debug(ctx context.Context, msg string, args ...any) {
	slogLogger{}.log(ctx, slog.LevelDebug, msg, args)
}

// Info logs with the logger of the process.
func Info(ctx context.Context, msg string, args ...any) {
	slogLogger{}.log(ctx, slog.LevelInfo, msg, args)
}

// Warn logs with the logger of the process.
func Warn(ctx context.Context, msg string, args ...any) {
	slogLogger{}.log(ctx, slog.LevelWarn, msg, args)
}

// Error logs with the logger of the process.
func Error(ctx context.Context, msg string, args ...any) {
	slogLogger{}.log(ctx, slog.LevelError, msg, args)
}

// With returns a Logger that adds args to every record and follows the
// logger of the process.
func With(args ...any) Logger { return slogLogger{}.With(args...) }
