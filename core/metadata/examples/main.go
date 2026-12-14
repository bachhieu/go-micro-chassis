// Command examples reads the Kubernetes Downward API variables, merges them
// with values set in code and logs the result.
//
//	POD_NAME=svc-7d9 POD_IP=10.1.2.3 go run ./core/metadata/examples
package main

import (
	"context"
	"log/slog"
	"os"

	"github.com/bachhieu/go-micro-chassis/core/metadata"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stdout, nil))

	info := metadata.Info{Name: "notification-service", Version: "1.4.2", Environment: "dev"}.
		Merge(metadata.FromEnv(os.Getenv))
	log.Info("metadata", "info", info)

	// The app puts Info in the context of every module call.
	ctx := metadata.NewContext(context.Background(), info)
	if got, ok := metadata.FromContext(ctx); ok {
		log.With(got.Attrs()...).Info("module log line")
	}
}
