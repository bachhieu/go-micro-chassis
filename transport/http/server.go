// Package httpserver is a net/http server that runs as a chassis Transport:
//
//	srv := httpserver.New(router, httpserver.WithHealth(a))
//	err := chassis.New(a, srv).Serve()
//
// It reads its settings from the config section servers.<name>
// ("servers.http" by default) in Init, binds in Serve and calls ready once
// it listens, and drains in-flight requests in Shutdown. Every request goes
// through the request ID, access log and recovery middleware. With
// WithHealth it answers the probes: /healthz (liveness), /startupz
// (startup) and /readyz (readiness, with the health report as JSON).
package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/bachhieu/go-micro-chassis/app/health"
	"github.com/bachhieu/go-micro-chassis/logger"
	"github.com/bachhieu/go-micro-chassis/transport/internal/netserver"
)

// DefaultAddr is the listen address when neither the config section, an
// option nor the app config (app.addr) sets one.
const DefaultAddr = ":5000"

// Config is the config section of a server. Durations are strings such as
// "5s" in the file.
type Config struct {
	// Addr is the listen address, such as ":5000". Empty means app.addr,
	// then DefaultAddr.
	Addr string `koanf:"addr"`
	// ReadHeaderTimeout bounds reading the request headers.
	ReadHeaderTimeout time.Duration `koanf:"read_header_timeout"`
	// ReadTimeout bounds reading the whole request, body included.
	ReadTimeout time.Duration `koanf:"read_timeout"`
	// WriteTimeout bounds writing the response.
	WriteTimeout time.Duration `koanf:"write_timeout"`
	// IdleTimeout bounds how long a keep-alive connection waits for the
	// next request.
	IdleTimeout time.Duration `koanf:"idle_timeout"`
}

// DefaultConfig returns the settings used when the config sets nothing.
func DefaultConfig() Config {
	return Config{
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
}

// Server is an HTTP server that implements chassis.Transport.
type Server struct {
	name    string
	handler http.Handler
	cfg     Config
	addr    string // WithAddr
	addrSet bool   // WithAddr was given: it wins over the config
	cfgSet  bool   // WithConfig was given: the config section is not read
	noLog   bool   // WithoutAccessLog was given
	otel    []otelhttp.Option
	health  health.Prober
	log     logger.Logger
	net     *netserver.Server // name, address, listener, Serve and Shutdown
}

// Option configures a Server.
type Option func(*Server)

// WithName sets the server name, also the key of its config section under
// servers (app.ServersSection). The default is "http"; use http-main,
// http-admin, ... for several servers.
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

// WithConfig sets the whole config and skips the config section, e.g. for a
// server whose section is read by its owner. An empty Addr still falls back
// to app.addr, then DefaultAddr.
func WithConfig(c Config) Option {
	return func(s *Server) {
		s.cfg = c
		s.cfgSet = true
	}
}

// WithoutAccessLog serves without the access log, e.g. for an admin server
// scraped every few seconds.
func WithoutAccessLog() Option {
	return func(s *Server) { s.noLog = true }
}

// WithTracerProvider sets where the server spans go. The default is the
// global provider (otel.GetTracerProvider).
func WithTracerProvider(tp trace.TracerProvider) Option {
	return func(s *Server) { s.otel = append(s.otel, otelhttp.WithTracerProvider(tp)) }
}

// WithMeterProvider sets where the http.server.* metrics go. The default
// is the global provider (otel.GetMeterProvider).
func WithMeterProvider(mp metric.MeterProvider) Option {
	return func(s *Server) { s.otel = append(s.otel, otelhttp.WithMeterProvider(mp)) }
}

// WithPropagator sets how the incoming trace context (traceparent, ...) is
// read. The default is the global propagator (otel.GetTextMapPropagator),
// which reads nothing until an SDK sets one.
func WithPropagator(p propagation.TextMapPropagator) Option {
	return func(s *Server) { s.otel = append(s.otel, otelhttp.WithPropagators(p)) }
}

// WithHealth serves the probes from p (pass the app): GET /healthz from
// p.Live and GET /startupz from p.Started answer 200 "ok" or 503; GET
// /readyz answers p.Health as JSON, 200 when healthy or degraded, else 503.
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

// New returns a server for handler. It does not listen until Serve.
func New(handler http.Handler, opts ...Option) *Server {
	if handler == nil {
		handler = http.NotFoundHandler()
	}
	s := &Server{name: "http", handler: handler, cfg: DefaultConfig(), log: logger.Default()}
	for _, opt := range opts {
		opt(s)
	}
	if s.addrSet { // whatever the order of WithAddr and WithConfig
		s.cfg.Addr = s.addr
	}
	s.net = netserver.New("httpserver", "http", s.name, s.log)
	s.net.SetAddr(s.cfg.Addr)
	return s
}

// Name returns the server name.
func (s *Server) Name() string { return s.net.Name() }

// Init reads the config section named after the server. Without a config,
// or without the section, it keeps the defaults. The address falls back to
// app.addr from ctx, then DefaultAddr.
func (s *Server) Init(ctx context.Context) error {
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
		cfg.Addr = netserver.AppAddr(ctx, DefaultAddr)
	}
	s.cfg = cfg
	s.net.SetAddr(cfg.Addr)
	return nil
}

// Serve listens on the configured address, calls ready and serves until
// Shutdown. It returns nil after Shutdown, or the error that stopped it
// (address in use, ...).
func (s *Server) Serve(ctx context.Context, ready func()) error {
	if s.net.ListenAddr() == "" {
		s.net.SetAddr(DefaultAddr)
	}
	s.net.Use(backend{&http.Server{
		Handler:           s.routes(),
		ReadHeaderTimeout: s.cfg.ReadHeaderTimeout,
		ReadTimeout:       s.cfg.ReadTimeout,
		WriteTimeout:      s.cfg.WriteTimeout,
		IdleTimeout:       s.cfg.IdleTimeout,
		BaseContext:       func(net.Listener) context.Context { return context.WithoutCancel(ctx) },
		ErrorLog:          logger.NewStdLog(s.log),
	}})
	return s.net.Serve(ctx, ready) //nolint:wrapcheck // already names the server
}

// Shutdown stops accepting connections and waits for in-flight requests
// until ctx is done, then closes the remaining connections.
func (s *Server) Shutdown(ctx context.Context) error {
	return s.net.Shutdown(ctx) //nolint:wrapcheck // already names the server
}

// backend is the net/http part of the server.
type backend struct{ srv *http.Server }

func (b backend) Serve(ctx context.Context, ln net.Listener) error {
	stop := context.AfterFunc(ctx, func() { _ = b.srv.Close() })
	defer stop()
	if err := b.srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err //nolint:wrapcheck // netserver names the server
	}
	return nil
}

func (b backend) Shutdown(ctx context.Context) error {
	err := b.srv.Shutdown(ctx)
	if err != nil {
		_ = b.srv.Close()
	}
	return err //nolint:wrapcheck // netserver names the server
}

// Addr returns the address the server listens on, or "" before Serve has
// bound. With port 0 it is the port picked by the system.
func (s *Server) Addr() string { return s.net.Addr() }

// ListenAddr returns the configured address, known after Init. App uses it
// to fail startup when two servers share a port (app.Listener).
func (s *Server) ListenAddr() string { return s.net.ListenAddr() }

// routes is the handler served: health probes outside the middleware, so
// they are neither traced nor access-logged, then the middleware around the
// handler. Spans and the http.server.* metrics go to the global OTel
// providers: a no-op until an SDK (the observability module) is installed.
func (s *Server) routes() http.Handler {
	// Request ID, then the span (traceparent in, server span out), then the
	// access log (which logs the trace ID), then panic recovery, so a panic
	// is a 500 in the log and in the span.
	h := Recover(s.log, s.handler)
	if !s.noLog {
		h = AccessLog(s.log, h)
	}
	h = otelhttp.NewHandler(h, s.name, s.otel...)
	h = RequestID(h)
	if s.health == nil {
		return h
	}
	mux := http.NewServeMux()
	mux.Handle("GET /healthz", probe(s.health.Live))
	mux.Handle("GET /startupz", probe(s.health.Started))
	mux.Handle("GET /readyz", readiness(s.health))
	mux.Handle("/", h)
	return mux
}

// readiness answers the health report as JSON.
func readiness(p health.Prober) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		report := p.Health(r.Context())
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if !report.Ready() {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		_ = json.NewEncoder(w).Encode(report)
	})
}

func probe(ok func() bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if !ok() {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("unavailable\n"))
			return
		}
		_, _ = w.Write([]byte("ok\n"))
	})
}
