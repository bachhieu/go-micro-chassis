// Command examples builds a few chassis lifecycle errors and logs them.
//
//	go run ./examples/errors
package main

import (
	"errors"
	"log/slog"
	"os"

	chassis "github.com/bachhieu/go-micro-chassis"
)

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, nil)))

	// A module failed to init; stopping the modules started before it also failed.
	initErr := &chassis.Error{
		Module:   "postgres",
		Phase:    chassis.PhaseInit,
		Code:     chassis.CodeInitFailed,
		Cause:    errors.New("dial tcp 10.0.0.5:5432: connection refused"),
		Rollback: []error{errors.New("redis: close: connection reset")},
	}
	slog.Error("startup failed", "err", initErr)
	slog.Info("message", "text", initErr.Error())

	// Several modules failed during shutdown.
	shutdownErr := &chassis.AggregateError{Errors: []*chassis.Error{
		{Module: "http", Phase: chassis.PhaseStop, Code: chassis.CodeTimeout, Cause: chassis.ErrShutdownTimeout},
		{Module: "kafka", Phase: chassis.PhaseStop, Code: chassis.CodeStopFailed, Cause: errors.New("flush: broker down")},
	}}
	slog.Error("shutdown failed", "err", shutdownErr)

	// Callers inspect errors with errors.Is / errors.As.
	var ce *chassis.Error
	slog.Info("inspect",
		"is_shutdown_timeout", errors.Is(shutdownErr, chassis.ErrShutdownTimeout),
		"is_kafka_stop", errors.Is(shutdownErr, &chassis.Error{Module: "kafka", Phase: chassis.PhaseStop}),
		"is_panic", errors.Is(shutdownErr, &chassis.Error{Code: chassis.CodePanic}),
		"first_module", func() string {
			if errors.As(shutdownErr, &ce) {
				return ce.Module
			}
			return ""
		}(),
		"stop_failures", len(shutdownErr.ByPhase(chassis.PhaseStop)),
	)
}
