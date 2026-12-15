// Command examples runs an App with a worker pool configured in
// config.yaml (section workers.emails), submits a few tasks
// (one fails, one panics) and shuts down: the queued tasks are drained.
//
//	go run ./worker/examples
package main

import (
	"context"
	"errors"
	"time"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger"
	"github.com/bachhieu/go-micro-chassis/worker"
)

func main() {
	config.MustInit(config.WithFile("worker/examples/config.yaml"))
	defer logger.MustInit()()
	a := app.New(app.WithBanner(false))
	pool := worker.New("emails") // reads workers.emails
	_ = a.Register(pool)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	<-a.Running()

	log := logger.Default()
	reqCtx := logger.WithAttrs(context.Background(), "request_id", "req-42")
	for i := range 3 {
		_ = pool.Submit(reqCtx, func(ctx context.Context) error {
			time.Sleep(50 * time.Millisecond) // sending an email
			log.Info(ctx, "email sent", "n", i)
			return nil
		})
	}
	_ = pool.Submit(reqCtx, func(context.Context) error { return errors.New("smtp: mailbox full") })
	_ = pool.Submit(reqCtx, func(context.Context) error { panic("template missing") })

	cancel() // as SIGTERM: Stop drains the queue
	log.Info(context.Background(), "run returned", "err", <-done)
}
