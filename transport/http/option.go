package httpserver

import (
	"cmp"

	"github.com/bachhieu/go-micro-chassis/app/health"
)

// Option configures a Server.
type Option func(*Server)

// WithName sets the server name, also the key of its config section under
// servers. The default is "http"; use http-main,
// http-admin, ... for several servers.
func WithName(name string) Option {
	return func(s *Server) { s.name = cmp.Or(name, s.name) }
}

// WithAddr sets the listen address; it wins over the config.
func WithAddr(addr string) Option {
	return func(s *Server) { s.addr = addr }
}

// WithConfig sets the whole config and skips the config section, e.g. for a
// server whose section is read by its owner. An empty Addr still falls back
// to app.addr, then DefaultAddr.
func WithConfig(c Config) Option {
	return func(s *Server) {
		s.cfg, s.cfgSet = c, true
	}
}

// WithoutAccessLog serves without the access log, e.g. for an admin server
// scraped every few seconds.
func WithoutAccessLog() Option {
	return func(s *Server) { s.noLog = true }
}

// WithHealth serves the probes from p (pass the app): GET /healthz from
// p.Live, GET /startupz from p.Started and GET /readyz from p.Health answer
// 200 "ok" or 503 "unavailable". A degraded app is ready.
func WithHealth(p health.Prober) Option {
	return func(s *Server) { s.health = p }
}

// WithHealthReport is WithHealth with the health report as JSON on GET /readyz:
// the name and status of every module. Use it only on a server that clients
// cannot reach, such as the admin server.
func WithHealthReport(p health.Prober) Option {
	return func(s *Server) { s.health, s.healthReport = p, true }
}
