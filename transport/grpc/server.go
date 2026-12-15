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
	"sync"

	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc/filters"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"google.golang.org/grpc"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/reflection"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/app/health"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// DefaultAddr is the listen address when neither the config section nor an
// option sets one.
const DefaultAddr = ":9090"

// Config is the config section of a server.
type Config struct {
	// Addr is the listen address, such as ":9090".
	Addr string `koanf:"addr"`
	// Reflection registers the reflection service (grpcurl, ...). Enable it
	// only where clients may list the API, such as dev.
	Reflection bool `koanf:"reflection"`
}

// Server is a gRPC server that implements chassis.Transport.
type Server struct {
	name     string
	register func(*grpc.Server)
	cfg      Config
	addrSet  bool
	health   health.Prober
	log      logger.Logger
	srvOpts  []grpc.ServerOption
	otel     []otelgrpc.Option

	mu  sync.Mutex
	srv *grpc.Server
	ln  net.Listener
}

// Option configures a Server.
type Option func(*Server)

// WithName sets the server name, also the key of its config section under
// servers (app.ServersSection). The default is "grpc".
func WithName(name string) Option {
	return func(s *Server) {
		if name != "" {
			s.name = name
		}
	}
}

// WithAddr sets the listen address; it wins over the config.
func WithAddr(addr string) Option {
	return func(s *Server) {
		s.cfg.Addr = addr
		s.addrSet = true
	}
}

// WithHealth serves grpc.health.v1 from p (pass the app): service "" is
// SERVING when p.Health is healthy or degraded, service "liveness" when p
// is live, service "startup" when p has started.
func WithHealth(p health.Prober) Option {
	return func(s *Server) { s.health = p }
}

// WithLogger sets the logger for server events and access logs. The default
// is logger.Default(); wrap a *slog.Logger with logger.FromSlog.
func WithLogger(l logger.Logger) Option {
	return func(s *Server) {
		if l != nil {
			s.log = l
		}
	}
}

// WithServerOptions adds grpc.ServerOption values (credentials, keepalive,
// message size, more interceptors, ...). Interceptors given here run after
// the built-in ones.
func WithServerOptions(opts ...grpc.ServerOption) Option {
	return func(s *Server) { s.srvOpts = append(s.srvOpts, opts...) }
}

// WithTracerProvider sets where the server spans go. The default is the
// global provider (otel.GetTracerProvider).
func WithTracerProvider(tp trace.TracerProvider) Option {
	return func(s *Server) { s.otel = append(s.otel, otelgrpc.WithTracerProvider(tp)) }
}

// WithMeterProvider sets where the rpc.server.* metrics go. The default is
// the global provider (otel.GetMeterProvider).
func WithMeterProvider(mp metric.MeterProvider) Option {
	return func(s *Server) { s.otel = append(s.otel, otelgrpc.WithMeterProvider(mp)) }
}

// WithPropagator sets how the incoming trace context is read from the
// metadata. The default is the global propagator, which reads nothing until
// an SDK sets one.
func WithPropagator(p propagation.TextMapPropagator) Option {
	return func(s *Server) { s.otel = append(s.otel, otelgrpc.WithPropagators(p)) }
}

// New returns a server whose services are added by register, called once
// the grpc.Server exists. It does not listen until Serve.
func New(register func(*grpc.Server), opts ...Option) *Server {
	s := &Server{name: "grpc", register: register, log: logger.Default()}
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
	if err := config.UnmarshalKey(app.ServersSection+"."+s.name, &cfg); err != nil && !errors.Is(err, config.ErrNotInitialized) {
		return fmt.Errorf("grpcserver %s: %w", s.name, err)
	}
	if s.addrSet {
		cfg.Addr = s.cfg.Addr
	}
	if cfg.Addr == "" {
		cfg.Addr = DefaultAddr
	}

	// The stats handler wraps every call, so the span (and its trace ID in
	// the logs) exists before the interceptors run. Health checks are not
	// traced.
	otelOpts := append([]otelgrpc.Option{otelgrpc.WithFilter(filters.Not(filters.HealthCheck()))}, s.otel...)
	opts := append([]grpc.ServerOption{
		grpc.StatsHandler(otelgrpc.NewServerHandler(otelOpts...)),
		grpc.ChainUnaryInterceptor(unaryRequestID, unaryAccessLog(s.log), unaryRecover(s.log)),
		grpc.ChainStreamInterceptor(streamRequestID, streamAccessLog(s.log), streamRecover(s.log)), //nolint:contextcheck // interceptors use the call context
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

	s.mu.Lock()
	s.cfg = cfg
	s.srv = srv
	s.mu.Unlock()
	return nil
}

// Serve listens on the configured address, calls ready and serves until
// Shutdown. It returns nil after Shutdown, or the error that stopped it.
func (s *Server) Serve(ctx context.Context, ready func()) error {
	s.mu.Lock()
	srv, addr := s.srv, s.cfg.Addr
	s.mu.Unlock()
	if srv == nil {
		return fmt.Errorf("grpcserver %s: Serve called before Init", s.name)
	}

	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("grpcserver %s: %w", s.name, err)
	}
	s.mu.Lock()
	s.ln = ln
	s.mu.Unlock()

	// ctx is cancelled only to abort hard (shutdown deadline passed).
	stop := context.AfterFunc(ctx, srv.Stop)
	defer stop()

	s.log.Info(ctx, "grpc server listening", "server", s.name, "addr", ln.Addr().String())
	ready()
	if err := srv.Serve(ln); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
		return fmt.Errorf("grpcserver %s: %w", s.name, err)
	}
	return nil
}

// Shutdown stops accepting calls and waits for running ones (GracefulStop).
// When ctx is done first, for example because a stream stays open, it
// stops hard and returns the ctx error.
func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	srv := s.srv
	s.mu.Unlock()
	if srv == nil {
		return nil
	}
	s.log.Info(ctx, "grpc server draining", "server", s.name)
	done := make(chan struct{})
	go func() {
		srv.GracefulStop()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		srv.Stop()
		<-done
		return fmt.Errorf("grpcserver %s: graceful stop: %w", s.name, ctx.Err())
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

// ListenAddr returns the configured address, known after Init. App uses it
// to fail startup when two servers share a port (app.Listener).
func (s *Server) ListenAddr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg.Addr
}

// healthServer answers grpc.health.v1 from a Prober.
type healthServer struct {
	healthpb.UnimplementedHealthServer
	p health.Prober
}

// Health service names besides the overall service (""), which reports
// readiness.
const (
	// LivenessService reports liveness.
	LivenessService = "liveness"
	// StartupService reports the end of startup.
	StartupService = "startup"
)

func (h *healthServer) Check(ctx context.Context, req *healthpb.HealthCheckRequest) (*healthpb.HealthCheckResponse, error) {
	var ok bool
	switch req.GetService() {
	case "":
		ok = h.p.Health(ctx).Ready()
	case LivenessService:
		ok = h.p.Live()
	case StartupService:
		ok = h.p.Started()
	default:
		return nil, statusNotFound(req.GetService())
	}
	st := healthpb.HealthCheckResponse_NOT_SERVING
	if ok {
		st = healthpb.HealthCheckResponse_SERVING
	}
	return &healthpb.HealthCheckResponse{Status: st}, nil
}
