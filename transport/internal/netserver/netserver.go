// Package netserver is the part every server transport shares: the name,
// the config section, the listen address, the listener and the Serve and
// Shutdown sequence of chassis.Transport. A transport (transport/http,
// transport/fiber, transport/grpc) implements Backend and hands its
// chassis.Transport methods over to a Server.
package netserver

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// Backend is what differs between transports: the protocol server.
type Backend interface {
	// Serve accepts connections on ln until Shutdown, then returns nil. A
	// done ctx aborts the server hard: the shutdown deadline passed.
	Serve(ctx context.Context, ln net.Listener) error
	// Shutdown stops accepting and waits for in-flight requests until ctx
	// is done, then closes what is left and returns the error of ctx.
	Shutdown(ctx context.Context) error
}

// Server runs a Backend on a TCP listener. Create it with New.
type Server struct {
	pkg  string // prefix of errors, e.g. "httpserver"
	kind string // prefix of log messages, e.g. "http"
	name string
	log  logger.Logger

	mu      sync.Mutex
	backend Backend      // guarded by mu; nil until Use
	addr    string       // guarded by mu: the configured address
	ln      net.Listener // guarded by mu; nil until Serve has bound
}

// New returns the shared part of the server called name.
func New(pkg, kind, name string, log logger.Logger) *Server {
	return &Server{pkg: pkg, kind: kind, name: name, log: log}
}

// Name returns the server name, also the key of its section under
// app.ServersSection.
func (s *Server) Name() string { return s.name }

// LoadConfig reads the config section of the server into cfg, a pointer to
// a struct that holds the defaults. Without a config it keeps them.
func (s *Server) LoadConfig(cfg any) error {
	err := config.UnmarshalKey(app.ServersSection+"."+s.name, cfg)
	if err != nil && !errors.Is(err, config.ErrNotInitialized) {
		return s.wrap(err)
	}
	return nil
}

// AppAddr returns the address of the app config in ctx (app.addr), or
// fallback when it is not set.
func AppAddr(ctx context.Context, fallback string) string {
	if c, ok := app.ConfigFromContext(ctx); ok && c.Addr != "" {
		return c.Addr
	}
	return fallback
}

// SetAddr sets the address Serve listens on.
func (s *Server) SetAddr(addr string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.addr = addr
}

// Use sets the backend. Until then Shutdown does nothing.
func (s *Server) Use(b Backend) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.backend = b
}

// Serve listens on the configured address, calls ready and serves until
// Shutdown. It returns nil after Shutdown, or the error that stopped it.
func (s *Server) Serve(ctx context.Context, ready func()) error {
	s.mu.Lock()
	backend, addr := s.backend, s.addr
	s.mu.Unlock()
	if backend == nil {
		return s.wrap(errors.New("Serve called before Init"))
	}

	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", addr)
	if err != nil {
		return s.wrap(err)
	}
	s.mu.Lock()
	s.ln = ln
	s.mu.Unlock()

	s.log.Info(ctx, s.kind+" server listening", "server", s.name, "addr", ln.Addr().String())
	ready()
	if err := backend.Serve(ctx, ln); err != nil {
		return s.wrap(err)
	}
	return nil
}

// Shutdown drains the backend within the deadline of ctx.
func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	backend := s.backend
	s.mu.Unlock()
	if backend == nil {
		return nil
	}
	s.log.Info(ctx, s.kind+" server draining", "server", s.name)
	if err := backend.Shutdown(ctx); err != nil {
		return s.wrap(err)
	}
	return nil
}

// Addr returns the address the server listens on, or "" before Serve has
// bound. With port 0 it is the port picked by the system.
func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ln == nil {
		return ""
	}
	return s.ln.Addr().String()
}

// ListenAddr returns the configured address, known after Init
// (app.Listener).
func (s *Server) ListenAddr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addr
}

func (s *Server) wrap(err error) error {
	return fmt.Errorf("%s %s: %w", s.pkg, s.name, err)
}

// LogAccess logs the access record of a request: at error when it failed
// on the server side, else at info.
func LogAccess(ctx context.Context, log logger.Logger, failed bool, msg string, attrs ...any) {
	if failed {
		log.Error(ctx, msg, attrs...)
		return
	}
	log.Info(ctx, msg, attrs...)
}
