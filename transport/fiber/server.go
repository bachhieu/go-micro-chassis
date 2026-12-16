// Package fiberserver is a Fiber (fasthttp) server that runs as a chassis
// Transport:
//
//	srv := fiberserver.New(func(r *fiber.App) {
//		r.Get("/orders", listOrders)
//	}, fiberserver.WithHealth(a))
//	err := chassis.New(a, srv).Serve()
//
// It reads its settings from the config section servers.<name>
// ("servers.http" by default) in Init and builds the fiber.App there, binds
// in Serve and calls ready once it listens, and drains in-flight requests in
// Shutdown. Every request goes through the request ID, access log and
// recovery middleware. With WithHealth it answers the probes: /healthz
// (liveness), /startupz (startup) and /readyz (readiness, with the health
// report as JSON).
package fiberserver

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"

	fiberotel "github.com/gofiber/contrib/v3/otel"

	"github.com/gofiber/fiber/v3"

	"github.com/bachhieu/go-micro-chassis/app/health"
	"github.com/bachhieu/go-micro-chassis/transport/cors"
	"github.com/bachhieu/go-micro-chassis/transport/internal/netserver"
)

// Server is a Fiber server that implements chassis.Transport.
type Server struct {
	routes func(*fiber.App)
	cfg    Config
	noLog  bool // WithoutAccessLog was given
	health health.Prober
	fcfg   func(*fiber.Config)
	net    *netserver.Server // name, address, listener, Serve and Shutdown

	mu  sync.Mutex
	app *fiber.App // guarded by mu; nil before Init
}

// New returns a server whose routes are added by routes, called in Init
// once the fiber.App exists, after the middleware. It does not listen
// until Serve.
func New(routes func(*fiber.App), opts ...Option) *Server {
	s := &Server{net: netserver.New("fiberserver", "fiber", "http"), routes: routes, cfg: DefaultConfig()}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// Name returns the server name.
func (s *Server) Name() string { return s.net.Name() }

// Init reads the config section named after the server, builds the
// fiber.App with the health routes, the middleware and then the routes.
// The address falls back to app.addr from ctx, then DefaultAddr.
func (s *Server) Init(ctx context.Context) error {
	cfg := s.cfg
	if err := s.net.LoadConfig(&cfg); err != nil {
		return err //nolint:wrapcheck // already names the server
	}
	policy, err := cors.New(cfg.CORS)
	if err != nil {
		return fmt.Errorf("fiberserver %s: %w", s.Name(), err)
	}
	cfg.Addr = s.net.ChooseAddr(cfg.Addr, netserver.AppAddr(ctx), DefaultAddr)

	fc := fiber.Config{
		ReadTimeout:  cfg.ReadTimeout,
		WriteTimeout: cfg.WriteTimeout,
		IdleTimeout:  cfg.IdleTimeout,
		BodyLimit:    cfg.BodyLimit,
		ErrorHandler: ErrorHandler,
	}
	if s.fcfg != nil {
		s.fcfg(&fc)
	}
	fa := fiber.New(fc)
	// Probes come before the middleware, so they are not access-logged.
	if s.health != nil {
		fa.Get("/healthz", probe(s.health.Live))
		fa.Get("/startupz", probe(s.health.Started))
		fa.Get("/readyz", readiness(s.health)) //nolint:contextcheck // the handler uses the request context
	}
	// Request ID, then the span (traceparent in, server span out), then the
	// access log (which logs the trace ID), then panic recovery.
	fa.Use(RequestID, fiberotel.New()) //nolint:contextcheck // middleware uses the request context
	if !s.noLog {
		fa.Use(AccessLog) //nolint:contextcheck // middleware uses the request context
	}
	if policy != nil {
		fa.Use(corsHeaders(policy)) //nolint:contextcheck // middleware uses the request context
	}
	fa.Use(Recover) //nolint:contextcheck // middleware uses the request context
	if s.routes != nil {
		s.routes(fa)
	}

	s.cfg = cfg
	s.mu.Lock()
	s.app = fa
	s.mu.Unlock()
	s.net.Use(backend{fa})
	return nil
}

// Serve listens on the configured address, calls ready and serves until
// Shutdown. It returns nil after Shutdown, or the error that stopped it.
func (s *Server) Serve(ctx context.Context, ready func()) error {
	return s.net.Serve(ctx, ready) //nolint:wrapcheck // already names the server
}

// Shutdown stops accepting connections and waits for in-flight requests
// until ctx is done.
func (s *Server) Shutdown(ctx context.Context) error {
	return s.net.Shutdown(ctx) //nolint:wrapcheck // already names the server
}

// backend is the Fiber part of the server.
type backend struct{ app *fiber.App }

// Serve relies on GracefulContext for the hard abort: once ctx is done, it
// shuts the server down without waiting.
func (b backend) Serve(ctx context.Context, ln net.Listener) error {
	return b.app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true, GracefulContext: ctx}) //nolint:wrapcheck // netserver names the server
}

func (b backend) Shutdown(ctx context.Context) error {
	if err := b.app.ShutdownWithContext(ctx); !errors.Is(err, fiber.ErrNotRunning) {
		return err //nolint:wrapcheck // netserver names the server
	}
	return nil
}

// Addr returns the address the server listens on, or "" before Serve has
// bound.
func (s *Server) Addr() string { return s.net.Addr() }

// App returns the fiber.App built by Init, or nil before Init.
func (s *Server) App() *fiber.App {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.app
}
