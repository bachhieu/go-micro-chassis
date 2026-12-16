// Package netserver is the part every server transport shares: the name,
// the config section, the choice of the listen address, the listener and the
// Serve and Shutdown sequence of chassis.Transport. A transport (transport/http,
// transport/fiber, transport/grpc) implements Backend and hands its
// chassis.Transport methods over to a Server.
package netserver

import (
	"cmp"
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

	fixedAddr  string // set with SetAddr: it wins over the config
	skipConfig bool   // the config section is not read

	mu      sync.Mutex
	backend Backend      // guarded by mu; nil until Use
	addr    string       // guarded by mu: the address to listen on
	ln      net.Listener // guarded by mu; nil until Serve has bound
}

// New returns the shared part of the server called name.
func New(pkg, kind, name string) *Server {
	return &Server{pkg: pkg, kind: kind, name: name}
}

// SetName replaces the name, unless name is empty.
func (s *Server) SetName(name string) {
	s.name = cmp.Or(name, s.name)
}

// SetAddr sets the address that wins over the config.
func (s *Server) SetAddr(addr string) { s.fixedAddr = addr }

// SkipConfig makes LoadConfig read nothing: the caller has the whole config.
func (s *Server) SkipConfig() { s.skipConfig = true }

// Name returns the server name, also the key of its section under
// app.ServersSection.
func (s *Server) Name() string { return s.name }

// LoadConfig reads the config section of the server into cfg, a pointer to
// a struct that holds the defaults. Without a config it keeps them.
func (s *Server) LoadConfig(cfg any) error {
	if s.skipConfig {
		return nil
	}
	err := config.UnmarshalKey(app.ServersSection+"."+s.name, cfg)
	if err != nil && !errors.Is(err, config.ErrNotInitialized) {
		return s.wrap(err)
	}
	return nil
}

// ChooseAddr sets the address Serve listens on and returns it: the one of
// SetAddr, else configured, else the first fallback that is not empty.
func (s *Server) ChooseAddr(configured string, fallbacks ...string) string {
	addr := cmp.Or(s.fixedAddr, configured, cmp.Or(fallbacks...))
	s.mu.Lock()
	defer s.mu.Unlock()
	s.addr = addr
	return addr
}

// AppAddr returns the address of the app config in ctx (app.addr), or "".
func AppAddr(ctx context.Context) string {
	c, _ := app.ConfigFromContext(ctx)
	return c.Addr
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

	logger.Info(ctx, s.kind+" server listening", "server", s.name, "addr", ln.Addr().String())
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
	logger.Info(ctx, s.kind+" server draining", "server", s.name)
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

func (s *Server) wrap(err error) error {
	return fmt.Errorf("%s %s: %w", s.pkg, s.name, err)
}

// LogAccess logs the access record of a request: at error when it failed
// on the server side, else at info.
func LogAccess(ctx context.Context, failed bool, msg string, attrs ...any) {
	if failed {
		logger.Error(ctx, msg, attrs...)
		return
	}
	logger.Info(ctx, msg, attrs...)
}
