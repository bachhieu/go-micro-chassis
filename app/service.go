package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/bachhieu/go-micro-chassis/core/module"
)

// Service is the simplest way to write a service: one type with three
// methods, run by RunService.
//
//   - Init prepares the service (open connections, read config). If it
//     fails, Run and Close are not called.
//   - Run does the work and blocks until ctx is cancelled, which happens
//     on SIGINT/SIGTERM. Returning before that, with or without an error,
//     stops the app with an error.
//   - Close releases what Init acquired, within the deadline of ctx. It is
//     called once Init succeeded, after Run has returned.
//
// The ctx of each method carries the instance metadata
// (metadata.FromContext). For several independent parts with their own
// readiness, timeouts and rollback, implement module.Module instead and
// register the modules on an App.
type Service interface {
	Init(ctx context.Context) error
	Run(ctx context.Context) error
	Close(ctx context.Context) error
}

// RunService runs svc as the only module of a new App and blocks until
// SIGINT or SIGTERM, or until svc.Run fails. It returns nil after a clean
// stop and otherwise the error of Run (see App.Run).
//
//	func main() {
//		if err := app.RunService(&myService{}, app.WithName("orders"), app.WithVersion(version)); err != nil {
//			os.Exit(1)
//		}
//	}
func RunService(svc Service, opts ...Option) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	a := New(opts...)
	if err := a.Register(ServiceModule(a.Info().Name, svc)); err != nil {
		return err
	}
	return a.Run(ctx)
}

// ServiceModule adapts svc to module.Module, so a Service can also be
// registered on an App next to other modules. name defaults to "service".
//
// Start calls ready at once and then svc.Run; Stop cancels the ctx of Run,
// waits for Run to return and calls svc.Close.
func ServiceModule(name string, svc Service) module.Module {
	if name == "" {
		name = "service"
	}
	return &serviceModule{name: name, svc: svc}
}

type serviceModule struct {
	name string
	svc  Service

	mu      sync.Mutex
	cancel  context.CancelFunc // cancels the ctx of Run; nil until Start
	stopped bool               // Stop was called
	runDone chan struct{}      // closed when Run returns; nil until Start
}

func (m *serviceModule) Name() string { return m.name }

func (m *serviceModule) Init(ctx context.Context) error { return m.svc.Init(ctx) }

func (m *serviceModule) Start(ctx context.Context, ready func()) error {
	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return nil
	}
	runCtx, cancel := context.WithCancel(ctx)
	m.cancel = cancel
	m.runDone = make(chan struct{})
	done := m.runDone
	m.mu.Unlock()
	defer close(done)
	defer cancel()

	ready()
	err := m.svc.Run(runCtx)
	if errors.Is(err, context.Canceled) && m.isStopped() {
		return nil // Run returned the ctx error after a normal stop
	}
	return err
}

func (m *serviceModule) isStopped() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stopped
}

func (m *serviceModule) Stop(ctx context.Context) error {
	m.mu.Lock()
	m.stopped = true
	cancel, done := m.cancel, m.runDone
	m.mu.Unlock()

	if cancel != nil {
		cancel()
		select {
		case <-done:
		case <-ctx.Done():
			return fmt.Errorf("waiting for Run to return: %w", ctx.Err())
		}
	}
	return m.svc.Close(ctx)
}
