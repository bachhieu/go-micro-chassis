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
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/app/health"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger"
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
	addrSet bool // WithAddr was given: it wins over the config
	cfgSet  bool // WithConfig was given: the config section is not read
	noLog   bool // WithoutAccessLog was given
	otel    []otelhttp.Option
	health  health.Prober
	log     logger.Logger

	mu  sync.Mutex
	srv *http.Server
	ln  net.Listener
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
		s.cfg.Addr = addr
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
	return s
}

// Name returns the server name.
func (s *Server) Name() string { return s.name }

// Init reads the config section named after the server. Without a config,
// or without the section, it keeps the defaults. The address falls back to
// app.addr from ctx, then DefaultAddr.
func (s *Server) Init(ctx context.Context) error {
	cfg := s.cfg
	if !s.cfgSet {
		if err := config.UnmarshalKey(app.ServersSection+"."+s.name, &cfg); err != nil && !errors.Is(err, config.ErrNotInitialized) {
			return fmt.Errorf("httpserver %s: %w", s.name, err)
		}
	}
	if s.addrSet {
		cfg.Addr = s.cfg.Addr
	}
	if cfg.Addr == "" {
		if ac, ok := app.ConfigFromContext(ctx); ok && ac.Addr != "" {
			cfg.Addr = ac.Addr
		} else {
			cfg.Addr = DefaultAddr
		}
	}
	s.mu.Lock()
	s.cfg = cfg
	s.mu.Unlock()
	return nil
}

// Serve listens on the configured address, calls ready and serves until
// Shutdown. It returns nil after Shutdown, or the error that stopped it
// (address in use, ...).
func (s *Server) Serve(ctx context.Context, ready func()) error {
	s.mu.Lock()
	cfg := s.cfg
	if cfg.Addr == "" {
		cfg.Addr = DefaultAddr
	}
	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           s.routes(),
		ReadHeaderTimeout: cfg.ReadHeaderTimeout,
		ReadTimeout:       cfg.ReadTimeout,
		WriteTimeout:      cfg.WriteTimeout,
		IdleTimeout:       cfg.IdleTimeout,
		BaseContext:       func(net.Listener) context.Context { return context.WithoutCancel(ctx) },
		ErrorLog:          logger.NewStdLog(s.log),
	}
	s.srv = srv
	s.mu.Unlock()

	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", cfg.Addr)
	if err != nil {
		return fmt.Errorf("httpserver %s: %w", s.name, err)
	}
	s.mu.Lock()
	s.ln = ln
	s.mu.Unlock()

	// ctx is cancelled only to abort hard (shutdown deadline passed).
	stop := context.AfterFunc(ctx, func() { _ = srv.Close() })
	defer stop()

	s.log.Info(ctx, "http server listening", "server", s.name, "addr", ln.Addr().String())
	ready()
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("httpserver %s: %w", s.name, err)
	}
	return nil
}

// Shutdown stops accepting connections and waits for in-flight requests
// until ctx is done, then closes the remaining connections.
func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	srv := s.srv
	s.mu.Unlock()
	if srv == nil {
		return nil
	}
	s.log.Info(ctx, "http server draining", "server", s.name)
	if err := srv.Shutdown(ctx); err != nil {
		_ = srv.Close()
		return fmt.Errorf("httpserver %s: %w", s.name, err)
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

// ListenAddr returns the configured address, known after Init. App uses it
// to fail startup when two servers share a port (app.Listener).
func (s *Server) ListenAddr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg.Addr
}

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
