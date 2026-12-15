// Command examples runs an App with a scheduler configured in config.yaml
// (section schedulers.jobs): one job fires every second, one fails, one is
// turned off by the config. It shuts down after a few runs.
//
//	go run ./scheduler/examples
package main

import (
	"context"
	"errors"
	"time"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger"
	"github.com/bachhieu/go-micro-chassis/scheduler"
)

func main() {
	config.MustInit(config.WithFile("scheduler/examples/config.yaml"))
	defer logger.MustInit()()
	log := logger.Default()

	s := scheduler.New("jobs") // reads schedulers.jobs
	_ = s.Add("refresh", "@every 1m", func(ctx context.Context) error {
		log.Info(ctx, "cache refreshed")
		return nil
	})
	_ = s.Add("flaky", "@every 2s", func(context.Context) error {
		return errors.New("upstream unavailable")
	})
	_ = s.Add("nightly", "0 3 * * *", func(ctx context.Context) error {
		log.Info(ctx, "nightly report") // never: disabled in config.yaml
		return nil
	})

	a := app.New(app.WithBanner(false))
	_ = a.Register(s)
	ctx, cancel := context.WithTimeout(context.Background(), 3500*time.Millisecond)
	defer cancel()
	err := a.Run(ctx) // the timeout plays SIGTERM

	st, _ := s.Stats("refresh")
	log.Info(context.Background(), "done", "err", err, "refresh_runs", st.Runs)
}
