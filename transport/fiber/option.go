package fiberserver

import (
	"github.com/gofiber/fiber/v3"

	"github.com/bachhieu/go-micro-chassis/app/health"
)

// Option configures a Server.
type Option func(*Server)

// WithName sets the server name, also the key of its config section under
// servers (app.ServersSection). The default is "http".
func WithName(name string) Option {
	return func(s *Server) { s.net.SetName(name) }
}

// WithAddr sets the listen address; it wins over the config.
func WithAddr(addr string) Option {
	return func(s *Server) { s.net.SetAddr(addr) }
}

// WithConfig sets the whole config and skips the config section. Start from
// DefaultConfig: a zero timeout means none. An empty Addr still falls back to
// app.addr, then DefaultAddr.
func WithConfig(c Config) Option {
	return func(s *Server) {
		s.cfg = c
		s.net.SkipConfig()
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

// WithFiberConfig changes the fiber.Config after the config section is
// applied, for settings this package does not expose (proxy headers, ...).
func WithFiberConfig(fn func(*fiber.Config)) Option {
	return func(s *Server) { s.fcfg = fn }
}
