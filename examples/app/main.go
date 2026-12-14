// Command examples runs a chassis App with two small modules and logs the
// lifecycle, then shows the error returned when a required module fails.
//
//	go run ./examples/app
package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	chassis "github.com/bachhieu/go-micro-chassis"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// db holds a client and has no background work: Start returns nil at once.
type db struct{ failInit bool }

func (d *db) Name() string { return "db" }

func (d *db) Init(ctx context.Context) error {
	if d.failInit {
		return errors.New("dial tcp 10.0.0.5:5432: connection refused")
	}
	logger.InfoContext(ctx, "db connected")
	return nil
}

func (d *db) Start(context.Context, func()) error { return nil }

func (d *db) Stop(ctx context.Context) error {
	logger.InfoContext(ctx, "db closed")
	return nil
}

// worker ticks in the background until stopped.
type worker struct{ stop chan struct{} }

func (w *worker) Name() string               { return "worker" }
func (w *worker) Init(context.Context) error { w.stop = make(chan struct{}); return nil }

func (w *worker) Start(ctx context.Context, ready func()) error {
	ready()
	t := time.NewTicker(100 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			logger.InfoContext(ctx, "worker tick")
		case <-w.stop:
			return nil
		case <-ctx.Done():
			return fmt.Errorf("worker aborted: %w", ctx.Err())
		}
	}
}

func (w *worker) Stop(context.Context) error {
	close(w.stop)
	return nil
}

func main() {
	// In a service: ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	ctx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
	defer cancel()

	app := chassis.New(chassis.WithName("demo"), chassis.WithVersion("dev"))
	if err := app.Register(&db{}, &worker{}); err != nil {
		logger.Error("register", "err", err)
		return
	}
	logger.Info("run returned", "err", app.Run(ctx))

	// A required module fails in Init: started modules are rolled back and
	// Run returns the error with module and phase.
	failing := chassis.New(chassis.WithName("demo-failing"))
	_ = failing.Register(&worker{}, &db{failInit: true})
	err := failing.Run(context.Background())

	var ce *chassis.Error
	if errors.As(err, &ce) {
		logger.Info("run failed", "module", ce.Module, "phase", ce.Phase, "code", ce.Code, "cause", ce.Cause)
	}
}
