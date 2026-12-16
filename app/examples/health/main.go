// Command examples runs an App with a required and an optional module that
// have a health check, and logs the health report the probes answer.
//
//	go run ./app/examples/health
package main

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// dep is a module with no background work and a health check.
type dep struct {
	name string
	err  error // what Check returns
}

func (d *dep) Name() string                        { return d.name }
func (*dep) Category() string                      { return "dependency" }
func (*dep) Validate(context.Context) error        { return nil }
func (d *dep) Init(context.Context) error          { return nil }
func (d *dep) Start(context.Context, func()) error { return nil }
func (d *dep) Stop(context.Context) error          { return nil }
func (d *dep) Check(context.Context) error         { return d.err }

func main() {
	config.MustInit(config.WithFile("app/examples/service.yaml"))
	logger.MustInit()
	defer logger.Close()

	svc := app.Instance()
	_ = svc.Register(&dep{name: "db"})                                           // required
	_ = svc.RegisterOptional(&dep{name: "cache", err: errors.New("redis down")}) // optional

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- svc.Run(ctx) }()
	for !svc.Started() {
		time.Sleep(10 * time.Millisecond)
	}

	report := svc.Health(ctx)
	body, _ := json.Marshal(report) // what /readyz answers: no error messages
	logger.Info(context.Background(), "health", "status", report.Status, "ready", svc.Ready(), "json", string(body))

	cancel()
	if err := <-done; err != nil {
		logger.Error(context.Background(), "run", "err", err)
	}
}
