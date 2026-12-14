// Command examples resolves the app config section of an App and logs it.
// Kubernetes Downward API variables fill the pod fields:
//
//	POD_NAME=svc-7d9 POD_IP=10.1.2.3 go run ./app/examples/config
package main

import (
	"context"
	"log/slog"
	"os"

	"github.com/bachhieu/go-micro-chassis/app"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stdout, nil))

	a := app.New(app.WithName("notification-service"), app.WithVersion("1.4.2"), app.WithLogger(log))
	cfg := a.Config()
	log.Info("config", "app", cfg)

	// The app puts Config in the context of every module call.
	ctx := app.ContextWithConfig(context.Background(), cfg)
	if got, ok := app.ConfigFromContext(ctx); ok {
		log.With(got.Attrs()...).Info("module log line")
	}
}
