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
	"errors"
	"fmt"
	"net"
	"net/http"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"github.com/bachhieu/go-micro-chassis/app/health"
	"github.com/bachhieu/go-micro-chassis/logger"
	"github.com/bachhieu/go-micro-chassis/transport/cors"
	"github.com/bachhieu/go-micro-chassis/transport/internal/netserver"
)

// Server is an HTTP server that implements chassis.Transport.
type Server struct {
	handler http.Handler
	cfg     Config
	cors    *cors.Policy // built by Init; nil: CORS is off
	noLog   bool         // WithoutAccessLog was given
	health  health.Prober
	net     *netserver.Server // name, address, listener, Serve and Shutdown
}

// New returns a server for handler. It does not listen until Serve.
func New(handler http.Handler, opts ...Option) *Server {
	if handler == nil {
		handler = http.NotFoundHandler()
	}
	s := &Server{net: netserver.New("httpserver", "http", "http"), handler: handler, cfg: DefaultConfig()}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// Name returns the server name.
func (s *Server) Name() string { return s.net.Name() }

// Init reads the config section named after the server and builds the
// http.Server. Without a config, or without the section, it keeps the
// defaults. The address falls back to app.addr from ctx, then DefaultAddr.
func (s *Server) Init(ctx context.Context) error {
	cfg := s.cfg
	if err := s.net.LoadConfig(&cfg); err != nil {
		return err //nolint:wrapcheck // already names the server
	}
	policy, err := cors.New(cfg.CORS)
	if err != nil {
		return fmt.Errorf("httpserver %s: %w", s.Name(), err)
	}
	cfg.Addr = s.net.ChooseAddr(cfg.Addr, netserver.AppAddr(ctx), DefaultAddr)
	s.cfg, s.cors = cfg, policy
	s.net.Use(backend{&http.Server{
		Handler:           s.routes(),
		ReadHeaderTimeout: cfg.ReadHeaderTimeout,
		ReadTimeout:       cfg.ReadTimeout,
		WriteTimeout:      cfg.WriteTimeout,
		IdleTimeout:       cfg.IdleTimeout,
		ErrorLog:          logger.NewStdLog(logger.Default()),
	}})
	return nil
}

// Serve listens on the configured address, calls ready and serves until
// Shutdown. It returns nil after Shutdown, or the error that stopped it
// (address in use, ...).
func (s *Server) Serve(ctx context.Context, ready func()) error {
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
	b.srv.BaseContext = func(net.Listener) context.Context { return context.WithoutCancel(ctx) }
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

// routes is the handler served: health probes outside the middleware, so
// they are neither traced nor access-logged, then the middleware around the
// handler. Spans and the http.server.* metrics go to the global OTel
// providers: a no-op until an SDK (the observability module) is installed.
func (s *Server) routes() http.Handler {
	// Request ID, then the span (traceparent in, server span out), then the
	// access log (which logs the trace ID), then panic recovery, so a panic
	// is a 500 in the log and in the span.
	h := Recover(s.handler)
	if s.cors != nil {
		h = corsHeaders(s.cors, h)
	}
	if !s.noLog {
		h = AccessLog(h)
	}
	h = otelhttp.NewHandler(h, s.Name())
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
