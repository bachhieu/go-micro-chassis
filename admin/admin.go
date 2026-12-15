// Package admin serves the operational endpoints of a service on their own
// listener, by default on localhost only:
//
//	GET /healthz, /startupz, /readyz  probes of the app
//	GET /buildinfo                    module, version, commit (JSON)
//	/metrics, ...                     handlers given with WithHandler
//	/debug/pprof/                     only when the config sets pprof: true
//
// Pass it to chassis.New after the main transport: it starts before the API
// and stops after it, so the probes answer while the API drains.
//
//	obs := observability.New()
//	a := app.New()
//	_ = a.Register(obs, db)
//	err := chassis.New(a, api, admin.New(a, admin.WithHandler("/metrics", obs.Handler()))).Serve()
//
// Its config section is servers.<name> (servers.admin by default):
//
//	servers:
//	  admin:
//	    addr: 127.0.0.1:9090 # the default; ":9090" exposes it on every interface
//	    pprof: false
package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/pprof"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/app/buildinfo"
	"github.com/bachhieu/go-micro-chassis/app/health"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger"
	httpserver "github.com/bachhieu/go-micro-chassis/transport/http"
)

// DefaultAddr is the listen address when the config sets none: localhost,
// so the admin endpoints are not exposed unless the config says so.
const DefaultAddr = "127.0.0.1:9090"

// Config is the section servers.<name>.
type Config struct {
	// Addr is the listen address. Empty means DefaultAddr; it never falls
	// back to app.addr.
	Addr string `koanf:"addr"`
	// Pprof serves /debug/pprof/. It exposes memory and goroutine dumps,
	// which may hold secrets: turn it on only to debug, never on a public
	// address.
	Pprof bool `koanf:"pprof"`
}

// Server is the admin server. It implements chassis.Transport and
// app.Listener.
type Server struct {
	name     string
	prober   health.Prober
	handlers []route
	cfg      Config
	cfgSet   bool
	log      logger.Logger

	http *httpserver.Server // built by Init
}

type route struct {
	pattern string
	handler http.Handler
}

// Option configures a Server.
type Option func(*Server)

// WithName sets the server name, also its config section under servers.
// The default is "admin".
func WithName(name string) Option {
	return func(s *Server) {
		if name != "" {
			s.name = name
		}
	}
}

// WithHandler serves h at pattern (a net/http ServeMux pattern), e.g.
// "/metrics".
func WithHandler(pattern string, h http.Handler) Option {
	return func(s *Server) { s.handlers = append(s.handlers, route{pattern, h}) }
}

// WithConfig sets the config and skips the config section.
func WithConfig(c Config) Option {
	return func(s *Server) { s.cfg, s.cfgSet = c, true }
}

// WithLogger sets the logger. The default is logger.Default().
func WithLogger(l logger.Logger) Option {
	return func(s *Server) {
		if l != nil {
			s.log = l
		}
	}
}

// New returns an admin server answering the probes from p (pass the app).
func New(p health.Prober, opts ...Option) *Server {
	s := &Server{name: "admin", prober: p, log: logger.Default()}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// Name returns the server name.
func (s *Server) Name() string { return s.name }

// Init reads the config section and builds the routes.
func (s *Server) Init(ctx context.Context) error {
	cfg := s.cfg
	if !s.cfgSet {
		if err := config.UnmarshalKey(app.ServersSection+"."+s.name, &cfg); err != nil && !errors.Is(err, config.ErrNotInitialized) {
			return fmt.Errorf("admin %s: %w", s.name, err)
		}
	}
	if cfg.Addr == "" {
		cfg.Addr = DefaultAddr
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /buildinfo", buildInfo)
	for _, r := range s.handlers {
		mux.Handle(r.pattern, r.handler)
	}
	if cfg.Pprof {
		mux.HandleFunc("/debug/pprof/", pprof.Index)
		mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
		mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
		mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
		mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
		s.log.Warn(ctx, "pprof enabled on the admin server", "server", s.name, "addr", cfg.Addr)
	}

	httpCfg := httpserver.DefaultConfig()
	httpCfg.Addr = cfg.Addr
	httpCfg.WriteTimeout = 0 // pprof profiles stream for up to 30s, or longer
	s.cfg = cfg
	s.http = httpserver.New(mux,
		httpserver.WithName(s.name),
		httpserver.WithConfig(httpCfg),
		httpserver.WithHealth(s.prober),
		httpserver.WithoutAccessLog(),
		httpserver.WithLogger(s.log),
	)
	return s.http.Init(ctx) //nolint:wrapcheck // already names the server
}

// Serve listens and serves until Shutdown.
func (s *Server) Serve(ctx context.Context, ready func()) error {
	if s.http == nil {
		return fmt.Errorf("admin %s: Serve before Init", s.name)
	}
	return s.http.Serve(ctx, ready) //nolint:wrapcheck // already names the server
}

// Shutdown stops the server within the deadline of ctx.
func (s *Server) Shutdown(ctx context.Context) error {
	if s.http == nil {
		return nil
	}
	return s.http.Shutdown(ctx) //nolint:wrapcheck // already names the server
}

// ListenAddr returns the configured address, known after Init
// (app.Listener).
func (s *Server) ListenAddr() string {
	if s.http == nil {
		return ""
	}
	return s.http.ListenAddr()
}

// Addr returns the bound address, or "" before Serve has bound.
func (s *Server) Addr() string {
	if s.http == nil {
		return ""
	}
	return s.http.Addr()
}

func buildInfo(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(buildinfo.Read())
}
