package grpcserver

import (
	"context"
	"fmt"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"

	"github.com/bachhieu/go-micro-chassis/auth"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// authorizationKey is the metadata key that carries the token.
const authorizationKey = "authorization"

// authPolicy says who may call which method.
type authPolicy struct {
	authenticator auth.Authenticator
	public        map[string]bool     // methods that need no token
	roles         map[string][]string // methods that need one of the roles
}

// WithAuth lets only calls with a valid "authorization: Bearer <token>" metadata
// reach the handlers, where auth.UserFrom(ctx) returns the user. The others get
// Unauthenticated; why is logged at debug. It covers every method, except those
// of WithPublic, the health service and reflection.
func WithAuth(a auth.Authenticator) Option {
	return func(s *Server) { s.auth.authenticator = a }
}

// WithPublic lets anyone call the methods, such as "/shop.Orders/List". A token
// sent to them is not read.
func WithPublic(methods ...string) Option {
	return func(s *Server) {
		if s.auth.public == nil {
			s.auth.public = map[string]bool{}
		}
		for _, method := range methods {
			s.auth.public[method] = true
		}
	}
}

// WithRole lets only users with one of the roles call method, such as
// "/shop.Orders/Delete". The others get PermissionDenied.
func WithRole(method string, roles ...string) Option {
	return func(s *Server) {
		if s.auth.roles == nil {
			s.auth.roles = map[string][]string{}
		}
		s.auth.roles[method] = roles
	}
}

// validate reports methods that srv does not have: a typing mistake would leave
// the real method without its role.
func (p *authPolicy) validate(srv *grpc.Server) error {
	if p.authenticator == nil {
		if len(p.public) > 0 || len(p.roles) > 0 {
			return fmt.Errorf("WithPublic and WithRole need WithAuth")
		}
		return nil
	}
	known := map[string]bool{}
	for service, info := range srv.GetServiceInfo() {
		for _, method := range info.Methods {
			known["/"+service+"/"+method.Name] = true
		}
	}
	for method := range p.public {
		if !known[method] {
			return fmt.Errorf("WithPublic: the server has no method %q", method)
		}
	}
	for method, roles := range p.roles {
		switch {
		case !known[method]:
			return fmt.Errorf("WithRole: the server has no method %q", method)
		case p.public[method]:
			return fmt.Errorf("method %q is in WithPublic and in WithRole", method)
		case len(roles) == 0:
			return fmt.Errorf("WithRole: no role for method %q", method)
		}
	}
	return nil
}

// authorize returns ctx with the user that calls method, or the contract.Error
// that refuses the call.
func (p *authPolicy) authorize(ctx context.Context, method string) (context.Context, error) {
	if p.authenticator == nil || p.public[method] || strings.HasPrefix(method, healthPrefix) || strings.HasPrefix(method, reflectionPrefix) {
		return ctx, nil
	}
	var header string
	if v := metadata.ValueFromIncomingContext(ctx, authorizationKey); len(v) > 0 {
		header = v[0]
	}
	ctx, err := auth.Authenticate(ctx, p.authenticator, header)
	if err != nil {
		logger.Debug(ctx, "request not authenticated", "err", err)
		return ctx, err //nolint:wrapcheck // a contract.Error for toStatus
	}
	if roles := p.roles[method]; roles != nil {
		return ctx, auth.CheckRole(ctx, roles...) //nolint:wrapcheck // a contract.Error for toStatus
	}
	return ctx, nil
}

func (p *authPolicy) unary(ctx context.Context, req any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
	ctx, err := p.authorize(ctx, info.FullMethod)
	if err != nil {
		return nil, err
	}
	return next(ctx, req)
}

func (p *authPolicy) stream(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, next grpc.StreamHandler) error {
	ctx, err := p.authorize(ss.Context(), info.FullMethod)
	if err != nil {
		return err
	}
	return next(srv, &ctxStream{ServerStream: ss, ctx: ctx})
}
