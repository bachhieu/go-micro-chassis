// Command examples configures slog with the logger package and logs a few
// records.
//
//	go run ./logger/examples
package main

import (
	"context"
	"log/slog"

	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger"
)

func main() {
	config.MustInit(
		config.WithFile("logger/examples/service.yaml"),
		config.WithEnv("APP"), // e.g. APP_LOG__FORMAT=console
	)
	defer logger.MustInit("log")()

	slog.Debug("service starting", "version", "dev")

	// Sensitive keys are redacted.
	slog.Info("user login", "user", "an", "password", "p@ss", "session_id", "s-123")

	// Attributes stored in the context appear on every record logged with it.
	ctx := logger.WithAttrs(context.Background(), "request_id", "req-42")
	slog.InfoContext(ctx, "order created", "order_id", 1001)
	slog.WarnContext(ctx, "payment slow", "elapsed_ms", 950)
}
