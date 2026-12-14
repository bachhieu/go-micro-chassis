// Command examples builds a few chassis lifecycle errors and logs them.
//
//	go run ./core/chassiserr/examples
package main

import (
	"errors"
	"log/slog"
	"os"

	"github.com/bachhieu/go-micro-chassis/core/chassiserr"
)

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, nil)))

	// A module failed to init; stopping the modules started before it also failed.
	initErr := &chassiserr.Error{
		Module:   "postgres",
		Phase:    chassiserr.PhaseInit,
		Code:     chassiserr.CodeInitFailed,
		Cause:    errors.New("dial tcp 10.0.0.5:5432: connection refused"),
		Rollback: []error{errors.New("redis: close: connection reset")},
	}
	slog.Error("startup failed", "err", initErr)
	slog.Info("message", "text", initErr.Error())

	// Several modules failed during shutdown.
	shutdownErr := &chassiserr.AggregateError{Errors: []*chassiserr.Error{
		{Module: "http", Phase: chassiserr.PhaseStop, Code: chassiserr.CodeTimeout, Cause: chassiserr.ErrShutdownTimeout},
		{Module: "kafka", Phase: chassiserr.PhaseStop, Code: chassiserr.CodeStopFailed, Cause: errors.New("flush: broker down")},
	}}
	slog.Error("shutdown failed", "err", shutdownErr)

	// Callers inspect errors with errors.Is / errors.As.
	var ce *chassiserr.Error
	slog.Info("inspect",
		"is_shutdown_timeout", errors.Is(shutdownErr, chassiserr.ErrShutdownTimeout),
		"is_kafka_stop", errors.Is(shutdownErr, &chassiserr.Error{Module: "kafka", Phase: chassiserr.PhaseStop}),
		"is_panic", errors.Is(shutdownErr, &chassiserr.Error{Code: chassiserr.CodePanic}),
		"first_module", func() string {
			if errors.As(shutdownErr, &ce) {
				return ce.Module
			}
			return ""
		}(),
		"stop_failures", len(shutdownErr.ByPhase(chassiserr.PhaseStop)),
	)
}
