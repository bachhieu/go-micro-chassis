// Command examples runs an App with two small modules and logs the
// lifecycle. With the argument "fail" it shows the error returned when a
// required module fails.
//
//	go run ./app/examples/modules
//	go run ./app/examples/modules fail
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/app/apperr"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// db holds a client and has no background work: Start returns nil at once.
type db struct{ failInit bool }

func (d *db) Name() string                 { return "db" }
func (*db) Category() string               { return "database" }
func (*db) Validate(context.Context) error { return nil }
func (*db) Check(context.Context) error    { return nil }

func (d *db) Init(ctx context.Context) error {
	if info, ok := app.ConfigFromContext(ctx); ok {
		logger.Info(ctx, "db init", "host", info.Hostname)
	}
	if d.failInit {
		return errors.New("dial tcp 10.0.0.5:5432: connection refused")
	}
	logger.Info(ctx, "db connected")
	return nil
}

func (d *db) Start(context.Context, func()) error { return nil }

func (d *db) Stop(ctx context.Context) error {
	logger.Info(ctx, "db closed")
	return nil
}

// worker ticks in the background until stopped.
type worker struct{ stop chan struct{} }

func (w *worker) Name() string                 { return "worker" }
func (*worker) Category() string               { return "worker" }
func (*worker) Validate(context.Context) error { return nil }
func (*worker) Check(context.Context) error    { return nil }
func (w *worker) Init(context.Context) error   { w.stop = make(chan struct{}); return nil }

func (w *worker) Start(ctx context.Context, ready func()) error {
	ready()
	t := time.NewTicker(100 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			logger.Info(ctx, "worker tick")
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
	config.MustInit(
		config.WithFile("app/examples/service.yaml"),
		config.WithEnv("APP"), // e.g. APP_LOG__FORMAT=json
	)
	logger.MustInit()
	defer logger.Close()

	// In a service: ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	ctx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
	defer cancel()

	svc := app.Instance()
	if err := svc.Register(&worker{}, &db{failInit: slices.Contains(os.Args[1:], "fail")}); err != nil {
		logger.Error(context.Background(), "register", "err", err)
		return
	}
	err := svc.Run(ctx)

	// When a required module fails in Init, the initialized modules are
	// stopped and Run returns the error with module and phase.
	var ce *apperr.Error
	if errors.As(err, &ce) {
		logger.Info(context.Background(), "run failed", "module", ce.Module, "phase", ce.Phase, "code", ce.Code, "cause", ce.Cause)
		return
	}
	logger.Info(context.Background(), "run returned", "err", err)
}
