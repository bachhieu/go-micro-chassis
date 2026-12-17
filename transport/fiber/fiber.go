// Package fiberserver is a Fiber (fasthttp) server to run with transport.New:
//
//	srv := fiberserver.New(func(r *fiber.App) {
//		r.Get("/orders", listOrders)
//	})
//	err := chassis.New(a, transport.New(srv)).Serve()
//
// Its config section, servers.fiber, takes addr, access_log,
// slow_threshold, cors and every key of fiber.Config. Every request goes through the request ID, tracing, access log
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
	"github.com/bachhieu/go-micro-chassis/contract"
	"github.com/bachhieu/go-micro-chassis/idempotency"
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
	app *fiber.App // guarded by mu; nil before Init
}

// New returns a server whose routes are added by routes, called in Init
// once the fiber.App exists, after the middleware. It does not listen
// until Serve.
func New(routes func(*fiber.App)) *Server {
	return &Server{routes: routes}
}

// Name returns the server name.
func (s *Server) Name() string { return "Fiber" }

// Addr returns the address of the config, or "" before Init.
func (s *Server) Addr() string { return s.addr }

// Init reads the config section and builds the fiber.App with the middleware
// and then the routes.
func (s *Server) Init(ctx context.Context) error {
	fiConf := DefaultConfig()
	err := config.UnmarshalWithTag(keyConfig, tagConfig, &fiConf)
	if err != nil {
		return fmt.Errorf("fiberserver: %w", err)
	}

	policy, err := cors.NewWithKey(keyConfig + ".cors")
	if err != nil {
		return fmt.Errorf("fiberserver: %w", err)
	}
	guard, err := idempotency.Load(ctx, s.Name())
	if err != nil {
		return fmt.Errorf("fiberserver: %w", err)
	}
	s.addr = config.GetString(keyConfig+".addr", DefaultAddr)

	fiConf.ErrorHandler = ErrorHandler
	fa := fiber.New(fiConf)
	// The probes come first, so they are not access-logged.
	fa.Use(Health)
	fa.Use(RequestID, fiberotel.New(), AccessLog(contract.AccessLog{ //nolint:contextcheck // middleware uses the request context
		Enabled:       config.GetBool(keyConfig+".access_log", true),
		SlowThreshold: config.GetDuration(keyConfig+".slow_threshold", contract.DefaultSlowThreshold),
	}))
	if policy != nil {
		fa.Use(corsHeaders(policy)) //nolint:contextcheck // middleware uses the request context
	}
	fa.Use(Recover) //nolint:contextcheck // middleware uses the request context

	if guard != nil {
		fa.Use(idempotent(guard)) //nolint:contextcheck // middleware uses the request context
	}
	if s.routes != nil {
		s.routes(fa)
	}

	s.mu.Lock()
	s.app = fa
	s.mu.Unlock()
	return nil
}

// Serve listens on the configured address, calls ready and serves until
// Shutdown. It returns nil after Shutdown, or the error that stopped it
// (address in use, ...). A done ctx stops the server too, waiting for
// in-flight requests at most 10s, the default of Fiber.
func (s *Server) Serve(ctx context.Context, ready func()) error {
	fa := s.App()
	if fa == nil {
		return errors.New("fiber server: Serve called before Init")
	}

	cfg := fiber.ListenConfig{
		DisableStartupMessage: true,
		GracefulContext:       ctx,
		ListenerAddrFunc: func(addr net.Addr) {
			logger.Info(ctx, "fiber server listening", "module", s.Name(), "addr", addr.String())
		},
		BeforeServeFunc: func(*fiber.App) error { // the port is bound
			ready()
			return nil
		},
	}
	if err := fa.Listen(s.addr, cfg); err != nil {
		return fmt.Errorf("fiber server: %w", err)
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
	logger.Info(ctx, "fiber server draining", "module", s.Name())
	if err := fa.ShutdownWithContext(ctx); err != nil && !errors.Is(err, fiber.ErrNotRunning) {
		return fmt.Errorf("fiber server: %w", err)
	}
	return nil
}

// App returns the fiber.App built by Init, or nil before Init.
func (s *Server) App() *fiber.App {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.app
}
