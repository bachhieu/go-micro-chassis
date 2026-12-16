// Command examples resolves the app config section of an App and logs it.
// Kubernetes Downward API variables fill the pod fields:
//
//	POD_NAME=svc-7d9 POD_IP=10.1.2.3 go run ./app/examples/config
package main

import (
	"context"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/logger"
)

func main() {
	a := app.Instance(app.WithName("notification-service"), app.WithVersion("1.4.2"))
	cfg := a.Config()
	logger.Info(context.Background(), "config", "app", cfg)

	// The app puts Config in the context of every module call.
	ctx := app.ContextWithConfig(context.Background(), cfg)
	if got, ok := app.ConfigFromContext(ctx); ok {
		logger.Info(ctx, "module log line", "pod", got.PodName)
	}
}
