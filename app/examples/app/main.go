// Command examples runs an App without modules and logs its config.
//
//	go run ./app/examples/app
package main

import (
	"context"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/logger"
)

func main() {

	// In a service: ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	// ctx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
	// defer cancel()

	svc := app.New()
	if err := svc.Register(); err != nil {
		logger.Error("register", "err", err)
		return
	}
	logger.Info("metadata", "info", svc.Config())
	logger.Info("run returned", "err", svc.Run(context.Background()))
}
