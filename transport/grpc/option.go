package grpcserver

import (
	"google.golang.org/grpc"

	"github.com/bachhieu/go-micro-chassis/app/health"
)

// Option configures a Server.
type Option func(*Server)

// WithName sets the server name, also the key of its config section under
// servers (app.ServersSection). The default is "grpc".
func WithName(name string) Option {
	return func(s *Server) { s.net.SetName(name) }
}

// WithAddr sets the listen address; it wins over the config.
func WithAddr(addr string) Option {
	return func(s *Server) { s.net.SetAddr(addr) }
}

// WithConfig sets the whole config and skips the config section. An empty
// Addr still falls back to DefaultAddr.
func WithConfig(c Config) Option {
	return func(s *Server) {
		s.cfg = c
		s.net.SkipConfig()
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

// WithServerOptions adds grpc.ServerOption values (credentials, keepalive,
// message size, more interceptors, ...). Interceptors given here run after
// the built-in ones.
func WithServerOptions(opts ...grpc.ServerOption) Option {
	return func(s *Server) { s.srvOpts = append(s.srvOpts, opts...) }
}
