// Package fiberserver is a Fiber (fasthttp) server to run with transport.New:
//
//	srv := fiberserver.New(func(r *fiber.App) {
//		r.Get("/orders", listOrders)
//	})
//	err := chassis.New(a, transport.New(srv)).Serve()
//
// Its config section, servers.fiber, takes addr, cors and every key of
// fiber.Config. Every request goes through the request ID, tracing, access log
// and recovery middleware.
package fiberserver

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"

	fiberotel "github.com/gofiber/contrib/v3/otel"

	"github.com/gofiber/fiber/v3"

	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger"
	"github.com/bachhieu/go-micro-chassis/transport/cors"
)

// Kind is the key of the config section under servers.
const (
	Kind      = "fiber"
	keyConfig = "servers." + Kind
	tagConfig = "json"
)

// Server is a Fiber server. Create it with New.
type Server struct {
	routes func(*fiber.App)
	addr   string // set by Init

	mu  sync.Mutex
	app *fiber.App   // guarded by mu; nil before Init
	ln  net.Listener // guarded by mu; nil before Serve has bound
}

// New returns a server whose routes are added by routes, called in Init
// once the fiber.App exists, after the middleware. It does not listen
// until Serve.
func New(routes func(*fiber.App)) *Server {
	return &Server{routes: routes}
}

// Name returns the server name.
func (s *Server) Name() string { return "Fiber" }

func (s *Server) Init(ctx context.Context) error {
	fiConf := DefaultConfig()
	err := config.UnmarshalWithTag(keyConfig, tagConfig, &fiConf)
	if err != nil && !errors.Is(err, config.ErrNotInitialized) {
		return fmt.Errorf("fiberserver: %w", err)
	}

	policy, err := cors.NewWithKey(keyConfig + ".cors")
	if err != nil {
		return fmt.Errorf("fiberserver: %w", err)
	}
	s.addr = config.GetString(keyConfig+".addr", DefaultAddr)

	fa := fiber.New(fiConf)
	// The probes come first, so they are not access-logged.
	fa.Use(Health)
	fa.Use(RequestID, fiberotel.New(), AccessLog) //nolint:contextcheck // middleware uses the request context
	if policy != nil {
		fa.Use(corsHeaders(policy)) //nolint:contextcheck // middleware uses the request context
	}
	fa.Use(Recover) //nolint:contextcheck // middleware uses the request context
	if s.routes != nil {
		s.routes(fa)
	}

	s.mu.Lock()
	s.app = fa
	s.mu.Unlock()
	return nil
}

// Serve listens on the configured address, calls ready and serves until
// Shutdown. It returns nil after Shutdown, or the error that stopped it. A
// done ctx aborts the server without waiting for in-flight requests.
func (s *Server) Serve(ctx context.Context, ready func()) error {
	fa := s.App()
	if fa == nil {
		return errors.New("fiberserver: Serve called before Init")
	}

	ready()
	if err := s.app.Listen(s.addr, fiber.ListenConfig{DisableStartupMessage: true, GracefulContext: ctx}); err != nil {
		return fmt.Errorf("fiberserver: %w", err)
	}
	return nil
}

// Shutdown stops accepting connections and waits for in-flight requests
// until ctx is done.
func (s *Server) Shutdown(ctx context.Context) error {
	fa := s.App()
	if fa == nil {
		return nil
	}
	logger.Info(ctx, "fiber server draining")
	if err := fa.ShutdownWithContext(ctx); err != nil && !errors.Is(err, fiber.ErrNotRunning) {
		return fmt.Errorf("fiberserver: %w", err)
	}
	return nil
}

// Addr returns the address the server listens on, or "" before Serve has
// bound.
func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ln == nil {
		return ""
	}
	return s.ln.Addr().String()
}

// App returns the fiber.App built by Init, or nil before Init.
func (s *Server) App() *fiber.App {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.app
}
