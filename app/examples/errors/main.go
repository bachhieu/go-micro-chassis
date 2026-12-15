// Command examples builds a few chassis lifecycle errors and logs them.
//
//	go run ./app/examples/errors
package main

import (
	"context"
	"errors"
	"log/slog"
	"os"

	"github.com/bachhieu/go-micro-chassis/app/apperr"
	"github.com/bachhieu/go-micro-chassis/logger"
)

func main() {
	log := logger.FromSlog(slog.New(slog.NewTextHandler(os.Stdout, nil)))
	ctx := context.Background()

	// A module failed to init; stopping the modules started before it also failed.
	initErr := &apperr.Error{
		Module:   "postgres",
		Phase:    apperr.PhaseInit,
		Code:     apperr.CodeInitFailed,
		Cause:    errors.New("dial tcp 10.0.0.5:5432: connection refused"),
		Rollback: []error{errors.New("redis: close: connection reset")},
	}
	log.Error(ctx, "startup failed", "err", initErr)
	log.Info(ctx, "message", "text", initErr.Error())

	// Several modules failed during shutdown.
	shutdownErr := &apperr.AggregateError{Errors: []*apperr.Error{
		{Module: "http", Phase: apperr.PhaseStop, Code: apperr.CodeTimeout, Cause: apperr.ErrShutdownTimeout},
		{Module: "kafka", Phase: apperr.PhaseStop, Code: apperr.CodeStopFailed, Cause: errors.New("flush: broker down")},
	}}
	log.Error(ctx, "shutdown failed", "err", shutdownErr)

	// Callers inspect errors with errors.Is / errors.As.
	var ce *apperr.Error
	log.Info(ctx, "inspect",
		"is_shutdown_timeout", errors.Is(shutdownErr, apperr.ErrShutdownTimeout),
		"is_kafka_stop", errors.Is(shutdownErr, &apperr.Error{Module: "kafka", Phase: apperr.PhaseStop}),
		"is_panic", errors.Is(shutdownErr, &apperr.Error{Code: apperr.CodePanic}),
		"first_module", func() string {
			if errors.As(shutdownErr, &ce) {
				return ce.Module
			}
			return ""
		}(),
		"stop_failures", len(shutdownErr.ByPhase(apperr.PhaseStop)),
	)
}
