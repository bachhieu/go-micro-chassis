// Package chassis serves a service: an app.Application with its
// infrastructure modules, plus the Transport (HTTP API, gRPC, ...) that
// exposes it.
//
//	a := app.Instance(app.WithName("orders"))
//	_ = a.Register(db, cache)            // infrastructure first
//	err := chassis.New(a, transport.New(srv)).Serve() // transport last, until SIGINT/SIGTERM
package chassis

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"syscall"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/transport"
)

// Errors returned by Serve.
var (
	// ErrNilApp means the Service has no app.
	ErrNilApp = errors.New("chassis: nil app")
	// ErrNilTransport means the Service has no transport.
	ErrNilTransport = errors.New("chassis: nil transport")
)

// Service is an app with the transports that expose it.
type Service struct {
	app        app.Application
	transports []transport.Transport
}

// New returns a Service made of a and its transports. Register the
// infrastructure modules on a before calling Serve.
//
// The first transport is the main one (the public API): it starts last and
// stops first, so it drains traffic while the other transports (admin,
// metrics, health) still answer.
func New(a app.Application, transports ...transport.Transport) *Service {
	return &Service{app: a, transports: transports}
}

// App returns the app of the service.
func (s *Service) App() app.Application { return s.app }

// Transports returns the transports of the service, main first.
func (s *Service) Transports() []transport.Transport { return s.transports }

// Serve registers the transports as the last modules of the app, so they
// start after the infrastructure modules and stop before them, then runs
// the app (app.Run) until SIGINT or SIGTERM. It returns nil after a clean
// stop and otherwise the error of Run.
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
	case len(s.transports) == 0:
		return ErrNilTransport
	}
	mods := make([]app.Module, len(s.transports))
	// Reverse order: the main transport is registered last, so it starts last
	// and stops first.
	for i, t := range s.transports {
		mods[len(mods)-1-i] = t
	}
	if err := s.app.Register(mods...); err != nil {
		return err //nolint:wrapcheck // registry error, matched with errors.Is
	}
	return s.app.Run(ctx) //nolint:wrapcheck // *apperr.AggregateError as documented
}
