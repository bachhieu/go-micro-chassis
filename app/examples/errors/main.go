// Command examples builds a few chassis lifecycle errors and logs them.
//
//	go run ./app/examples/errors
package main

import (
	"errors"
	"log/slog"
	"os"

	"github.com/bachhieu/go-micro-chassis/app"
)

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, nil)))

	// A module failed to init; stopping the modules started before it also failed.
	initErr := &app.Error{
		Module:   "postgres",
		Phase:    app.PhaseInit,
		Code:     app.CodeInitFailed,
		Cause:    errors.New("dial tcp 10.0.0.5:5432: connection refused"),
		Rollback: []error{errors.New("redis: close: connection reset")},
	}
	slog.Error("startup failed", "err", initErr)
	slog.Info("message", "text", initErr.Error())

	// Several modules failed during shutdown.
	shutdownErr := &app.AggregateError{Errors: []*app.Error{
		{Module: "http", Phase: app.PhaseStop, Code: app.CodeTimeout, Cause: app.ErrShutdownTimeout},
		{Module: "kafka", Phase: app.PhaseStop, Code: app.CodeStopFailed, Cause: errors.New("flush: broker down")},
	}}
	slog.Error("shutdown failed", "err", shutdownErr)

	// Callers inspect errors with errors.Is / errors.As.
	var ce *app.Error
	slog.Info("inspect",
		"is_shutdown_timeout", errors.Is(shutdownErr, app.ErrShutdownTimeout),
		"is_kafka_stop", errors.Is(shutdownErr, &app.Error{Module: "kafka", Phase: app.PhaseStop}),
		"is_panic", errors.Is(shutdownErr, &app.Error{Code: app.CodePanic}),
		"first_module", func() string {
			if errors.As(shutdownErr, &ce) {
				return ce.Module
			}
			return ""
		}(),
		"stop_failures", len(shutdownErr.ByPhase(app.PhaseStop)),
	)
}
