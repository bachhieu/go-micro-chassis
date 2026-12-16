// Package fiberserver is a Fiber (fasthttp) server that runs as a chassis
// Transport:
//
//	srv := fiberserver.New(func(r *fiber.App) {
//		r.Get("/orders", listOrders)
//	}, fiberserver.WithHealth(a))
//	err := chassis.New(a, srv).Serve()
//
// It reads its settings from the config section servers.<name>
// ("servers.http" by default) in Init and builds the fiber.App there, binds
// in Serve and calls ready once it listens, and drains in-flight requests in
// Shutdown. Every request goes through the request ID, access log and
// recovery middleware. With WithHealth it answers the probes: /healthz
// (liveness), /startupz (startup) and /readyz (readiness, with the health
// report as JSON).
package fiberserver

import (
	"context"
	"errors"
	"net"
	"sync"
	"time"

	fiberotel "github.com/gofiber/contrib/v3/otel"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/gofiber/fiber/v3"

	"github.com/bachhieu/go-micro-chassis/app/health"
	"github.com/bachhieu/go-micro-chassis/logger"
	"github.com/bachhieu/go-micro-chassis/transport/internal/netserver"
)

// DefaultAddr is the listen address when neither the config section, an
// option nor the app config (app.addr) sets one.
const DefaultAddr = ":8080"

// Config is the config section of a server. Durations are strings such as
// "5s" in the file.
type Config struct {
	// Addr is the listen address, such as ":8080". Empty means app.addr,
	// then DefaultAddr.
	Addr string `koanf:"addr"`
	// ReadTimeout bounds reading the whole request.
	ReadTimeout time.Duration `koanf:"read_timeout"`
	// WriteTimeout bounds writing the response.
	WriteTimeout time.Duration `koanf:"write_timeout"`
	// IdleTimeout bounds how long a keep-alive connection waits for the
	// next request.
	IdleTimeout time.Duration `koanf:"idle_timeout"`
	// BodyLimit is the largest request body in bytes.
	BodyLimit int `koanf:"body_limit"`
}

// DefaultConfig returns the settings used when the config sets nothing.
func DefaultConfig() Config {
	return Config{
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 30 * time.Second,
		IdleTimeout:  120 * time.Second,
		BodyLimit:    4 << 20,
	}
}

// Server is a Fiber server that implements chassis.Transport.
type Server struct {
	name    string
	routes  func(*fiber.App)
	cfg     Config
	addr    string // WithAddr
	addrSet bool   // WithAddr was given: it wins over the config
	cfgSet  bool   // WithConfig was given: the config section is not read
	noLog   bool   // WithoutAccessLog was given
	health  health.Prober
	log     logger.Logger
	fcfg    func(*fiber.Config)
	otel    []fiberotel.Option
	net     *netserver.Server // name, address, listener, Serve and Shutdown

	mu  sync.Mutex
	app *fiber.App // guarded by mu; nil before Init
}

// Option configures a Server.
type Option func(*Server)

// WithName sets the server name, also the key of its config section under
// servers (app.ServersSection). The default is "http".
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

// WithConfig sets the whole config and skips the config section. Start from
// DefaultConfig: a zero timeout means none. An empty Addr still falls back to
// app.addr, then DefaultAddr.
func WithConfig(c Config) Option {
	return func(s *Server) {
		s.cfg = c
		s.cfgSet = true
	}
}

// WithoutAccessLog serves without the access log, e.g. for a server scraped every
// few seconds.
func WithoutAccessLog() Option {
	return func(s *Server) { s.noLog = true }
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

// WithTracerProvider sets where the server spans go. The default is the
// global provider (otel.GetTracerProvider).
func WithTracerProvider(tp trace.TracerProvider) Option {
	return func(s *Server) { s.otel = append(s.otel, fiberotel.WithTracerProvider(tp)) }
}

// WithMeterProvider sets where the http.server.* metrics go. The default
// is the global provider (otel.GetMeterProvider).
func WithMeterProvider(mp metric.MeterProvider) Option {
	return func(s *Server) { s.otel = append(s.otel, fiberotel.WithMeterProvider(mp)) }
}

// WithPropagator sets how the incoming trace context is read. The default
// is the global propagator, which reads nothing until an SDK sets one.
func WithPropagator(p propagation.TextMapPropagator) Option {
	return func(s *Server) { s.otel = append(s.otel, fiberotel.WithPropagators(p)) }
}

// WithFiberConfig changes the fiber.Config after the config section is
// applied, for settings this package does not expose (error handler,
// proxy headers, ...).
func WithFiberConfig(fn func(*fiber.Config)) Option {
	return func(s *Server) { s.fcfg = fn }
}

// New returns a server whose routes are added by routes, called in Init
// once the fiber.App exists, after the middleware. It does not listen
// until Serve.
func New(routes func(*fiber.App), opts ...Option) *Server {
	s := &Server{name: "http", routes: routes, cfg: DefaultConfig(), log: logger.Default()}
	for _, opt := range opts {
		opt(s)
	}
	if s.addrSet { // whatever the order of WithAddr and WithConfig
		s.cfg.Addr = s.addr
	}
	s.net = netserver.New("fiberserver", "fiber", s.name, s.log)
	s.net.SetAddr(s.cfg.Addr)
	return s
}

// Name returns the server name.
func (s *Server) Name() string { return s.net.Name() }

// Init reads the config section named after the server, builds the
// fiber.App with the health routes, the middleware and then the routes.
// The address falls back to app.addr from ctx, then DefaultAddr.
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

	fc := fiber.Config{
		ReadTimeout:  cfg.ReadTimeout,
		WriteTimeout: cfg.WriteTimeout,
		IdleTimeout:  cfg.IdleTimeout,
		BodyLimit:    cfg.BodyLimit,
	}
	if s.fcfg != nil {
		s.fcfg(&fc)
	}
	fa := fiber.New(fc)
	// Probes come before the middleware, so they are not access-logged.
	if s.health != nil {
		fa.Get("/healthz", probe(s.health.Live))
		fa.Get("/startupz", probe(s.health.Started))
		fa.Get("/readyz", readiness(s.health)) //nolint:contextcheck // the handler uses the request context
	}
	// Request ID, then the span (traceparent in, server span out), then the
	// access log (which logs the trace ID), then panic recovery.
	fa.Use(RequestID, fiberotel.New(s.otel...)) //nolint:contextcheck // middleware uses the request context
	if !s.noLog {
		fa.Use(AccessLog(s.log)) //nolint:contextcheck // middleware uses the request context
	}
	fa.Use(Recover(s.log)) //nolint:contextcheck // middleware uses the request context
	if s.routes != nil {
		s.routes(fa)
	}

	s.cfg = cfg
	s.mu.Lock()
	s.app = fa
	s.mu.Unlock()
	s.net.SetAddr(cfg.Addr)
	return nil
}

// Serve listens on the configured address, calls ready and serves until
// Shutdown. It returns nil after Shutdown, or the error that stopped it.
func (s *Server) Serve(ctx context.Context, ready func()) error {
	if fa := s.App(); fa != nil {
		s.net.Use(backend{fa})
	}
	return s.net.Serve(ctx, ready) //nolint:wrapcheck // already names the server
}

// Shutdown stops accepting connections and waits for in-flight requests
// until ctx is done.
func (s *Server) Shutdown(ctx context.Context) error {
	return s.net.Shutdown(ctx) //nolint:wrapcheck // already names the server
}

// backend is the Fiber part of the server.
type backend struct{ app *fiber.App }

// Serve relies on GracefulContext for the hard abort: once ctx is done, it
// shuts the server down without waiting.
func (b backend) Serve(ctx context.Context, ln net.Listener) error {
	return b.app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true, GracefulContext: ctx}) //nolint:wrapcheck // netserver names the server
}

func (b backend) Shutdown(ctx context.Context) error {
	if err := b.app.ShutdownWithContext(ctx); !errors.Is(err, fiber.ErrNotRunning) {
		return err //nolint:wrapcheck // netserver names the server
	}
	return nil
}

// Addr returns the address the server listens on, or "" before Serve has
// bound.
func (s *Server) Addr() string { return s.net.Addr() }

// ListenAddr returns the configured address, known after Init. App uses it
// to fail startup when two servers share a port (app.Listener).
func (s *Server) ListenAddr() string { return s.net.ListenAddr() }

// App returns the fiber.App built by Init, or nil before Init.
func (s *Server) App() *fiber.App {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.app
}

// readiness answers the health report as JSON.
func readiness(p health.Prober) fiber.Handler {
	return func(c fiber.Ctx) error {
		report := p.Health(c.Context())
		c.Set(fiber.HeaderCacheControl, "no-store")
		status := fiber.StatusOK
		if !report.Ready() {
			status = fiber.StatusServiceUnavailable
		}
		return c.Status(status).JSON(report)
	}
}

func probe(ok func() bool) fiber.Handler {
	return func(c fiber.Ctx) error {
		c.Set(fiber.HeaderCacheControl, "no-store")
		if !ok() {
			return c.Status(fiber.StatusServiceUnavailable).SendString("unavailable\n")
		}
		return c.SendString("ok\n")
	}
}
