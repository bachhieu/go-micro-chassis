// Command examples configures slog with the logger package and logs a few
// records.
//
//	go run ./logger/examples
package main

import (
	"context"

	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger"
)

func main() {
	config.MustInit(
		config.WithFile("logger/examples/service.yaml"),
		config.WithEnv("APP"), // e.g. APP_LOG__FORMAT=console
	)
	defer logger.MustInit()()

	logger.Debug("service starting", "version", "dev")

	// Sensitive keys are redacted.
	logger.Info("user login", "user", "an", "password", "p@ss", "session_id", "s-123")

	// Attributes stored in the context appear on every record logged with it.
	ctx := logger.WithAttrs(context.Background(), "request_id", "req-42")
	logger.InfoContext(ctx, "order created", "order_id", 1001)

	// A logger with fixed attributes, e.g. per module.
	log := logger.With("module", "payment")
	log.WarnContext(ctx, "payment slow", "elapsed_ms", 950)
	logger.ErrorContext(ctx, "payment failed", "order_id", 1001)
}
