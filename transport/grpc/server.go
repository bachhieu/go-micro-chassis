// Package grpcserver is a gRPC server that runs as a chassis Transport:
//
//	srv := grpcserver.New(func(s *grpc.Server) {
//		pb.RegisterOrdersServer(s, orders)
//	}, grpcserver.WithHealth(a))
//	err := chassis.New(a, srv).Serve()
//
// It reads its settings from the config section servers.<name>
// ("servers.grpc" by default) in Init, binds in Serve and calls ready once
// it listens. Shutdown stops gracefully and, when its ctx is done (open
// streams), stops hard. Every call goes through the request ID, access log
// and recovery interceptors. With WithHealth it serves grpc.health.v1:
// the overall service ("") reports readiness from the app health,
// "liveness" reports liveness and "startup" reports the end of startup.
package grpcserver

import (
	"context"
	"errors"
	"fmt"
	"net"

	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc/filters"

	"google.golang.org/grpc"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/reflection"

	"github.com/bachhieu/go-micro-chassis/app/health"
	"github.com/bachhieu/go-micro-chassis/transport/internal/netserver"
)

// Server is a gRPC server that implements chassis.Transport.
type Server struct {
	register func(*grpc.Server)
	cfg      Config
	noLog    bool // WithoutAccessLog was given
	health   health.Prober
	srvOpts  []grpc.ServerOption
	net      *netserver.Server // name, address, listener, Serve and Shutdown
	srv      *grpc.Server      // built by Init
}

// New returns a server whose services are added by register, called once
// the grpc.Server exists. It does not listen until Serve.
func New(register func(*grpc.Server), opts ...Option) *Server {
	s := &Server{net: netserver.New("grpcserver", "grpc", "grpc"), register: register}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// Name returns the server name.
func (s *Server) Name() string { return s.net.Name() }

// Init reads the config section named after the server and builds the
// grpc.Server with its services.
func (s *Server) Init(context.Context) error {
	cfg := s.cfg
	if err := s.net.LoadConfig(&cfg); err != nil {
		return err //nolint:wrapcheck // already names the server
	}
	cfg.Addr = s.net.ChooseAddr(cfg.Addr, DefaultAddr)

	// The stats handler wraps every call, so the span (and its trace ID in
	// the logs) exists before the interceptors run. Health checks are not
	// traced.
	noHealth := otelgrpc.WithFilter(filters.Not(filters.HealthCheck()))
	unary := []grpc.UnaryServerInterceptor{unaryRequestID}
	stream := []grpc.StreamServerInterceptor{streamRequestID} //nolint:contextcheck // interceptors use the call context
	if !s.noLog {
		unary = append(unary, unaryAccessLog)
		stream = append(stream, streamAccessLog) //nolint:contextcheck // interceptors use the call context
	}
	opts := append([]grpc.ServerOption{
		grpc.StatsHandler(otelgrpc.NewServerHandler(noHealth)),
		grpc.ChainUnaryInterceptor(append(unary, unaryError, unaryRecover)...),
		grpc.ChainStreamInterceptor(append(stream, streamError, streamRecover)...), //nolint:contextcheck // interceptors use the call context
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

	s.cfg, s.srv = cfg, srv
	s.net.Use(backend{srv})
	return nil
}

// Serve listens on the configured address, calls ready and serves until
// Shutdown. It returns nil after Shutdown, or the error that stopped it.
func (s *Server) Serve(ctx context.Context, ready func()) error {
	return s.net.Serve(ctx, ready) //nolint:wrapcheck // already names the server
}

// Shutdown stops accepting calls and waits for running ones (GracefulStop).
// When ctx is done first, for example because a stream stays open, it
// stops hard and returns the ctx error.
func (s *Server) Shutdown(ctx context.Context) error {
	return s.net.Shutdown(ctx) //nolint:wrapcheck // already names the server
}

// backend is the gRPC part of the server.
type backend struct{ srv *grpc.Server }

func (b backend) Serve(ctx context.Context, ln net.Listener) error {
	stop := context.AfterFunc(ctx, b.srv.Stop)
	defer stop()
	if err := b.srv.Serve(ln); !errors.Is(err, grpc.ErrServerStopped) {
		return err //nolint:wrapcheck // netserver names the server
	}
	return nil
}

func (b backend) Shutdown(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		b.srv.GracefulStop()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		b.srv.Stop()
		<-done
		return fmt.Errorf("graceful stop: %w", ctx.Err())
	}
}

// Addr returns the address the server listens on, or "" before Serve has
// bound.
func (s *Server) Addr() string { return s.net.Addr() }
