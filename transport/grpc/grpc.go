// Package grpcserver is a gRPC server to run with transport.New:
//
//	srv := grpcserver.New(func(s *grpc.Server) {
//		pb.RegisterOrdersServer(s, orders)
//	}, grpcserver.WithHealth(a))
//	err := chassis.New(a, transport.New(srv)).Serve()
//
// It reads its settings from the config section servers.<name>
// ("servers.grpc" by default) in Init, binds in Serve and calls ready once
// it listens. Shutdown stops gracefully and, when its ctx is done (open
// streams), stops hard. Every call goes through the request ID, access log
// and recovery interceptors, and with WithAuth through the check of its token.
// With WithHealth it serves grpc.health.v1:
// the overall service ("") reports readiness from the app health,
// "liveness" reports liveness and "startup" reports the end of startup.
package grpcserver

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"sync"

	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc/filters"

	"google.golang.org/grpc"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/reflection"

	"github.com/bachhieu/go-micro-chassis/app/health"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/contract"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// Server is a gRPC server. Create it with New.
type Server struct {
	register func(*grpc.Server)
	name     string
	addr     string // set by WithAddr: it wins over the config
	cfg      Config
	cfgSet   bool // WithConfig was given: the section is not read
	health   health.Prober
	auth     authPolicy
	srvOpts  []grpc.ServerOption
	srv      *grpc.Server // built by Init

	mu sync.Mutex
	ln net.Listener // guarded by mu; nil before Serve has bound
}

// New returns a server whose services are added by register, called once
// the grpc.Server exists. It does not listen until Serve.
func New(register func(*grpc.Server), opts ...Option) *Server {
	s := &Server{name: "grpc", register: register, cfg: DefaultConfig()}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// Name returns the server name.
func (s *Server) Name() string { return s.name }

// Init reads the config section named after the server and builds the
// grpc.Server with its services.
func (s *Server) Init(context.Context) error {
	cfg := s.cfg
	if !s.cfgSet {
		if err := config.UnmarshalKey("servers."+s.name, &cfg); err != nil {
			return s.wrap(err)
		}
	}
	cfg.Addr = cmp.Or(s.addr, cfg.Addr, DefaultAddr)

	// The stats handler wraps every call, so the span (and its trace ID in
	// the logs) exists before the interceptors run. Health checks are not
	// traced.
	noHealth := otelgrpc.WithFilter(filters.Not(filters.HealthCheck()))
	unaryLog := unaryAccessLog(contract.AccessLog{Enabled: cfg.AccessLog, SlowThreshold: cfg.SlowThreshold})
	streamLog := streamAccessLog(contract.AccessLog{Enabled: cfg.AccessLog}) //nolint:contextcheck // interceptors use the call context
	opts := append([]grpc.ServerOption{
		grpc.StatsHandler(otelgrpc.NewServerHandler(noHealth)),
		grpc.ChainUnaryInterceptor(unaryRequestID, unaryLog, unaryError, unaryRecover, s.auth.unary),
		grpc.ChainStreamInterceptor(streamRequestID, streamLog, streamError, streamRecover, s.auth.stream), //nolint:contextcheck // interceptors use the call context
	}, s.srvOpts...)
	srv := grpc.NewServer(opts...)
	if s.register != nil {
		s.register(srv)
	}
	if s.health != nil {
		healthpb.RegisterHealthServer(srv, &healthServer{p: s.health})
	}
	if cfg.Reflection {
		reflection.Register(srv)
	}

	if err := s.auth.validate(srv); err != nil {
		return s.wrap(err)
	}

	s.cfg, s.srv = cfg, srv
	return nil
}

// Serve listens on the configured address, calls ready and serves until
// Shutdown. It returns nil after Shutdown, or the error that stopped it. A
// done ctx stops the server without waiting for running calls.
func (s *Server) Serve(ctx context.Context, ready func()) error {
	if s.srv == nil {
		return s.wrap(errors.New("Serve called before Init"))
	}
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", s.cfg.Addr)
	if err != nil {
		return s.wrap(err)
	}
	s.mu.Lock()
	s.ln = ln
	s.mu.Unlock()

	stop := context.AfterFunc(ctx, s.srv.Stop)
	defer stop()

	logger.Info(ctx, "grpc server listening", "module", s.name, "addr", ln.Addr().String())
	ready()
	if err := s.srv.Serve(ln); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
		return s.wrap(err)
	}
	return nil
}

// Shutdown stops accepting calls and waits for running ones (GracefulStop).
// When ctx is done first, for example because a stream stays open, it
// stops hard and returns the ctx error.
func (s *Server) Shutdown(ctx context.Context) error {
	if s.srv == nil {
		return nil
	}
	logger.Info(ctx, "grpc server draining", "module", s.name)
	done := make(chan struct{})
	go func() {
		s.srv.GracefulStop()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		s.srv.Stop()
		<-done
		return s.wrap(fmt.Errorf("graceful stop: %w", ctx.Err()))
	}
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

func (s *Server) wrap(err error) error { return fmt.Errorf("grpcserver %s: %w", s.name, err) }
