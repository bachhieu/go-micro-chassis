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
	// ErrNilTransport means the Service has no transport, or a nil one.
	ErrNilTransport = errors.New("chassis: nil transport")
)

// Service is an app with the transports that expose it.
type Service struct {
	app        app.Application
	transports []Transport
}

// New returns a Service made of a and its transports. Register the
// infrastructure modules on a before calling Serve.
//
// The first transport is the main one (the public API): it starts last and
// stops first, so it drains traffic while the other transports (admin,
// metrics, health) still answer.
func New(a app.Application, transports ...Transport) *Service {
	return &Service{app: a, transports: transports}
}

// App returns the app of the service.
func (s *Service) App() app.Application { return s.app }

// Transports returns the transports of the service, main first.
func (s *Service) Transports() []Transport { return s.transports }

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
	for i, t := range s.transports {
		if t == nil {
			return ErrNilTransport
		}
		// Reverse order: the main transport is registered last, so it
		// starts last and stops first.
		mods[len(mods)-1-i] = transportModule{t}
	}
	if err := s.app.Register(mods...); err != nil {
		return err //nolint:wrapcheck // registry error, matched with errors.Is
	}
	return s.app.Run(ctx) //nolint:wrapcheck // *apperr.AggregateError as documented
}

// transportModule runs a Transport as an app.Module.
type transportModule struct{ t Transport }

func (m transportModule) Name() string { return m.t.Name() }

func (transportModule) Category() string { return "transport" }

// Init calls the transport's Init(ctx) error method, if it has one, to read
// its config before any module starts.
func (m transportModule) Init(ctx context.Context) error {
	if i, ok := m.t.(interface{ Init(context.Context) error }); ok {
		return i.Init(ctx) //nolint:wrapcheck // lifecycle wraps it in *apperr.Error
	}
	return nil
}

// ListenAddr forwards the transport's configured address, if it has one, so
// App can detect two transports on one port (app.Listener).
func (m transportModule) ListenAddr() string {
	if l, ok := m.t.(app.Listener); ok {
		return l.ListenAddr()
	}
	return ""
}

func (m transportModule) Start(ctx context.Context, ready func()) error {
	return m.t.Serve(ctx, ready) //nolint:wrapcheck // lifecycle wraps it in *apperr.Error
}

func (m transportModule) Stop(ctx context.Context) error {
	return m.t.Shutdown(ctx) //nolint:wrapcheck // lifecycle wraps it in *apperr.Error
}
