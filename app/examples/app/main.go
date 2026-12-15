// Command examples runs an App without modules and logs its config.
//
//	go run ./app/examples/app
package main

import (
	"context"
	"time"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/logger"
)

func main() {

	// In a service: ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	ctx, cancel := context.WithTimeout(context.Background(), 1250*time.Millisecond)
	defer cancel()

	svc := app.New()
	if err := svc.Register(); err != nil {
		logger.Default().Error(context.Background(), "register", "err", err)
		return
	}
	logger.Default().Info(context.Background(), "metadata", "info", svc.Config())
	logger.Default().Info(context.Background(), "run returned", "err", svc.Run(ctx))
}
