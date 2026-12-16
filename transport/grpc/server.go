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
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"google.golang.org/grpc"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/reflection"

	"github.com/bachhieu/go-micro-chassis/app/health"
	"github.com/bachhieu/go-micro-chassis/logger"
	"github.com/bachhieu/go-micro-chassis/transport/internal/netserver"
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
	addr     string // WithAddr
	addrSet  bool   // WithAddr was given: it wins over the config
	cfgSet   bool   // WithConfig was given: the config section is not read
	noLog    bool   // WithoutAccessLog was given
	health   health.Prober
	log      logger.Logger
	srvOpts  []grpc.ServerOption
	otel     []otelgrpc.Option
	net      *netserver.Server // name, address, listener, Serve and Shutdown
	srv      *grpc.Server      // built by Init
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
		s.addr = addr
		s.addrSet = true
	}
}

// WithConfig sets the whole config and skips the config section. An empty
// Addr still falls back to DefaultAddr.
func WithConfig(c Config) Option {
	return func(s *Server) {
		s.cfg = c
		s.cfgSet = true
	}
}

// WithoutAccessLog serves without the access log.
func WithoutAccessLog() Option {
	return func(s *Server) { s.noLog = true }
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
	if s.addrSet { // whatever the order of WithAddr and WithConfig
		s.cfg.Addr = s.addr
	}
	s.net = netserver.New("grpcserver", "grpc", s.name, s.log)
	s.net.SetAddr(s.cfg.Addr)
	return s
}

// Name returns the server name.
func (s *Server) Name() string { return s.net.Name() }

// Init reads the config section named after the server and builds the
// grpc.Server with its services.
func (s *Server) Init(context.Context) error {
	cfg := s.cfg
	if !s.cfgSet {
		if err := s.net.LoadConfig(&cfg); err != nil {
			return err //nolint:wrapcheck // already names the server
		}
	}
	if s.addrSet {
		cfg.Addr = s.addr
	}
	if cfg.Addr == "" {
		cfg.Addr = DefaultAddr
	}

	// The stats handler wraps every call, so the span (and its trace ID in
	// the logs) exists before the interceptors run. Health checks are not
	// traced.
	otelOpts := append([]otelgrpc.Option{otelgrpc.WithFilter(filters.Not(filters.HealthCheck()))}, s.otel...)
	unary := []grpc.UnaryServerInterceptor{unaryRequestID}
	stream := []grpc.StreamServerInterceptor{streamRequestID} //nolint:contextcheck // interceptors use the call context
	if !s.noLog {
		unary = append(unary, unaryAccessLog(s.log))
		stream = append(stream, streamAccessLog(s.log)) //nolint:contextcheck // interceptors use the call context
	}
	opts := append([]grpc.ServerOption{
		grpc.StatsHandler(otelgrpc.NewServerHandler(otelOpts...)),
		grpc.ChainUnaryInterceptor(append(unary, unaryRecover(s.log))...),
		grpc.ChainStreamInterceptor(append(stream, streamRecover(s.log))...), //nolint:contextcheck // interceptors use the call context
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
	s.net.SetAddr(cfg.Addr)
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

// ListenAddr returns the configured address, known after Init. App uses it
// to fail startup when two servers share a port (app.Listener).
func (s *Server) ListenAddr() string { return s.net.ListenAddr() }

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
