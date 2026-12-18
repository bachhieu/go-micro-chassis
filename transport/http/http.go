// Package httpserver is a net/http server to run with transport.New:
//
//	srv := httpserver.New(router, httpserver.WithHealth(a))
//	err := chassis.New(a, transport.New(srv)).Serve()
//
// It reads its settings from the config section servers.<name>
// ("servers.http" by default) in Init, binds in Serve and calls ready once
// it listens, and drains in-flight requests in Shutdown. Every request goes
// through the request ID, access log and recovery middleware. With
// WithHealth it answers the probes: /healthz (liveness), /startupz
// (startup) and /readyz (readiness). WithHealthReport adds the health report
// to /readyz.
package httpserver

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/app/health"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/contract"
	"github.com/bachhieu/go-micro-chassis/idempotency"
	"github.com/bachhieu/go-micro-chassis/logger"
	"github.com/bachhieu/go-micro-chassis/transport/cors"
)

// Server is an HTTP server. Create it with New.
type Server struct {
	handler      http.Handler
	name         string
	addr         string // set by WithAddr: it wins over the config
	cfg          Config
	cfgSet       bool               // WithConfig was given: the section is not read
	cors         *cors.Policy       // built by Init; nil: CORS is off
	idempotency  *idempotency.Guard // built by Init; nil: it is off
	health       health.Prober
	healthReport bool         // WithHealthReport was given
	srv          *http.Server // built by Init

	mu sync.Mutex
	ln net.Listener // guarded by mu; nil before Serve has bound
}

// New returns a server for handler. It does not listen until Serve.
func New(handler http.Handler, opts ...Option) *Server {
	if handler == nil {
		handler = http.NotFoundHandler()
	}
	s := &Server{name: "http", handler: handler, cfg: DefaultConfig()}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// Name returns the server name.
func (s *Server) Name() string { return s.name }

// Init reads the config section named after the server and builds the
// http.Server. Without a config, or without the section, it keeps the
// defaults. The address falls back to app.addr from ctx, then DefaultAddr.
func (s *Server) Init(ctx context.Context) error {
	cfg := s.cfg
	if !s.cfgSet {
		if err := config.UnmarshalKey("servers."+s.name, &cfg); err != nil {
			return s.wrap(err)
		}
	}
	policy, err := cors.New(cfg.CORS)
	if err != nil {
		return s.wrap(err)
	}
	guard, err := idempotency.Load(ctx, s.name)
	if err != nil {
		return s.wrap(err)
	}
	appCfg, _ := app.ConfigFromContext(ctx)
	cfg.Addr = cmp.Or(s.addr, cfg.Addr, appCfg.Addr, DefaultAddr)
	s.cfg, s.cors, s.idempotency = cfg, policy, guard
	s.srv = &http.Server{
		Handler:           s.routes(),
		ReadHeaderTimeout: cfg.ReadHeaderTimeout,
		ReadTimeout:       cfg.ReadTimeout,
		WriteTimeout:      cfg.WriteTimeout,
		IdleTimeout:       cfg.IdleTimeout,
		ErrorLog:          logger.NewStdLog(logger.Default()),
	}
	return nil
}

// Serve listens on the configured address, calls ready and serves until
// Shutdown. It returns nil after Shutdown, or the error that stopped it
// (address in use, ...). A done ctx closes the server without waiting for
// in-flight requests.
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

	s.srv.BaseContext = func(net.Listener) context.Context { return context.WithoutCancel(ctx) }
	stop := context.AfterFunc(ctx, func() { _ = s.srv.Close() })
	defer stop()

	logger.Info(ctx, "http server listening", "module", s.name, "addr", ln.Addr().String())
	ready()
	if err := s.srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return s.wrap(err)
	}
	return nil
}

// Shutdown stops accepting connections and waits for in-flight requests
// until ctx is done, then closes the remaining connections.
func (s *Server) Shutdown(ctx context.Context) error {
	if s.srv == nil {
		return nil
	}
	logger.Info(ctx, "http server draining", "module", s.name)
	if err := s.srv.Shutdown(ctx); err != nil {
		_ = s.srv.Close()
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

func (s *Server) wrap(err error) error { return fmt.Errorf("httpserver %s: %w", s.name, err) }

// routes is the handler served: health probes outside the middleware, so
// they are neither traced nor access-logged, then the middleware around the
// handler. Spans and the http.server.* metrics go to the global OTel
// providers: a no-op until an SDK (the observability module) is installed.
func (s *Server) routes() http.Handler {
	// Request ID, then the span (traceparent in, server span out), then the
	// access log (which logs the trace ID), then panic recovery, so a panic
	// is a 500 in the log and in the span.
	// Route names the server span and sets http.route after the pattern that
	// s.handler matched, when it is a ServeMux; without it they would all be
	// "/", the pattern of the mux below.
	h := Route(s.handler)
	if s.idempotency != nil {
		h = idempotent(h, s.idempotency)
	}
	h = Recover(h)
	if s.cors != nil {
		h = corsHeaders(s.cors, h)
	}
	h = AccessLog(h, contract.AccessLog{Enabled: s.cfg.AccessLog, SlowThreshold: s.cfg.SlowThreshold})
	h = otelhttp.NewHandler(h, s.name, otelhttp.WithRouteTracking())
	h = RequestID(h)
	if s.health == nil {
		return h
	}
	mux := http.NewServeMux()
	mux.Handle("GET /healthz", probe(s.health.Live))
	mux.Handle("GET /startupz", probe(s.health.Started))
	if s.healthReport {
		mux.Handle("GET /readyz", readinessReport(s.health))
	} else {
		mux.Handle("GET /readyz", readiness(s.health))
	}
	mux.Handle("/", h)
	return mux
}
