// Command examples runs a Service: one type with Init, Run and Close.
//
//	go run ./app/examples/service
//
// A real main calls app.RunService, which stops on Ctrl+C or SIGTERM:
//
//	err := app.RunService(&orders{}, app.WithName("orders"), app.WithVersion("1.0.0"))
//
// Here the App is built by hand with a timeout so the example ends by itself.
package main

import (
	"context"
	"time"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/core/metadata"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// orders polls for new orders until it is stopped.
type orders struct{}

func (o *orders) Init(ctx context.Context) error {
	info, _ := metadata.FromContext(ctx)
	logger.InfoContext(ctx, "orders init", "service", info.Name, "instance", info.InstanceID)
	return nil
}

func (o *orders) Run(ctx context.Context) error {
	t := time.NewTicker(100 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			logger.InfoContext(ctx, "polling orders")
		case <-ctx.Done():
			return nil // normal stop
		}
	}
}

func (o *orders) Close(ctx context.Context) error {
	logger.InfoContext(ctx, "orders closed")
	return nil
}

func main() {
	config.MustInit(
		config.WithFile("app/examples/service.yaml"),
		config.WithEnv("APP"),
	)
	defer logger.MustInit()()

	ctx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
	defer cancel()

	svc := app.New(app.WithName("orders"), app.WithVersion("1.0.0"), app.WithBanner(true))
	_ = svc.Register(app.ServiceModule(svc.Info().Name, &orders{}))
	logger.Info("run returned", "err", svc.Run(ctx))
}
