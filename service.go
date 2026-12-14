// Package chassis serves a service: an app.Application with its
// infrastructure modules, plus the Transport (HTTP API, gRPC, ...) that
// exposes it.
//
//	a := app.New(app.WithName("orders"))
//	_ = a.Register(db, cache)            // infrastructure first
//	err := chassis.New(a, httpServer).Serve() // transport last, until SIGINT/SIGTERM
package chassis

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"syscall"

	"github.com/bachhieu/go-micro-chassis/app"
)

// Errors returned by Serve.
var (
	// ErrNilApp means the Service has no app.
	ErrNilApp = errors.New("chassis: nil app")
	// ErrNilTransport means the Service has no transport.
	ErrNilTransport = errors.New("chassis: nil transport")
)

// Service is an app with the transport that exposes it.
type Service struct {
	app       app.Application
	transport Transport
}

// New returns a Service made of a and t. Register the infrastructure
// modules on a before calling Serve.
func New(a app.Application, t Transport) *Service {
	return &Service{app: a, transport: t}
}

// App returns the app of the service.
func (s *Service) App() app.Application { return s.app }

// Transport returns the transport of the service.
func (s *Service) Transport() Transport { return s.transport }

// Serve registers the transport as the last module of the app, so it starts
// after the infrastructure modules and stops before them, then runs the app
// (app.Run) until SIGINT or SIGTERM. It returns nil after a clean stop and
// otherwise the error of Run.
func (s *Service) Serve() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return s.serve(ctx)
}

// serve is Serve with the ctx that stops the app.
func (s *Service) serve(ctx context.Context) error {
	switch {
	case s.app == nil:
		return ErrNilApp
	case s.transport == nil:
		return ErrNilTransport
	}
	if err := s.app.Register(transportModule{s.transport}); err != nil {
		return err //nolint:wrapcheck // registry error, matched with errors.Is
	}
	return s.app.Run(ctx) //nolint:wrapcheck // *app.AggregateError as documented
}

// transportModule runs a Transport as an app.Module.
type transportModule struct{ t Transport }

func (m transportModule) Name() string { return m.t.Name() }

func (transportModule) Init(context.Context) error { return nil }

func (m transportModule) Start(ctx context.Context, ready func()) error {
	return m.t.Serve(ctx, ready) //nolint:wrapcheck // lifecycle wraps it in *app.Error
}

func (m transportModule) Stop(ctx context.Context) error {
	return m.t.Shutdown(ctx) //nolint:wrapcheck // lifecycle wraps it in *app.Error
}
