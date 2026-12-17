package grpcserver

import (
	"context"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/bachhieu/go-micro-chassis/auth"
	"github.com/bachhieu/go-micro-chassis/contract"
)

// tokens is an Authenticator that knows the user of each token.
type tokens map[string]*auth.User

func (t tokens) Authenticate(_ context.Context, token string) (*auth.User, error) {
	if user, ok := t[token]; ok {
		return user, nil
	}
	return nil, contract.ErrUnauthorized
}

// ordersDesc is a service whose methods answer with the ID of the user: Get,
// Delete and List, and the stream Watch.
func ordersDesc() *grpc.ServiceDesc {
	user := func(ctx context.Context) *healthpb.HealthCheckRequest {
		u, ok := auth.UserFrom(ctx)
		if !ok {
			return &healthpb.HealthCheckRequest{Service: "nobody"}
		}
		return &healthpb.HealthCheckRequest{Service: u.ID}
	}
	method := func(name string) grpc.MethodDesc {
		return grpc.MethodDesc{MethodName: name, Handler: func(_ any, ctx context.Context, dec func(any) error, ic grpc.UnaryServerInterceptor) (any, error) {
			in := new(healthpb.HealthCheckRequest)
			if err := dec(in); err != nil {
				return nil, err
			}
			return ic(ctx, in, &grpc.UnaryServerInfo{FullMethod: "/shop.Orders/" + name},
				func(ctx context.Context, _ any) (any, error) { return user(ctx), nil })
		}}
	}
	return &grpc.ServiceDesc{
		ServiceName: "shop.Orders",
		HandlerType: (*any)(nil),
		Methods:     []grpc.MethodDesc{method("Get"), method("Delete"), method("List")},
		Streams: []grpc.StreamDesc{{StreamName: "Watch", ServerStreams: true, Handler: func(_ any, ss grpc.ServerStream) error {
			return ss.SendMsg(user(ss.Context()))
		}}},
	}
}

func newOrders(opts ...Option) *Server {
	opts = append([]Option{WithAddr("127.0.0.1:0")}, opts...)
	return New(func(s *grpc.Server) { s.RegisterService(ordersDesc(), nil) }, opts...)
}

func TestAuth(t *testing.T) {
	t.Parallel()
	known := tokens{"admin": {ID: "1", Roles: []string{"order-admin"}}, "buyer": {ID: "2"}}
	p := &probes{}
	p.ready.Store(true)
	conn := start(t, newOrders(WithAuth(known), WithPublic("/shop.Orders/List"),
		WithRole("/shop.Orders/Delete", "order-admin"), WithHealth(p)))

	tests := []struct {
		method, token string
		code          codes.Code
		user          string
	}{
		{method: "Get", code: codes.Unauthenticated},
		{method: "Get", token: "bad", code: codes.Unauthenticated},
		{method: "Get", token: "buyer", user: "2"},
		{method: "Delete", code: codes.Unauthenticated},
		{method: "Delete", token: "buyer", code: codes.PermissionDenied},
		{method: "Delete", token: "admin", user: "1"},
		{method: "List", user: "nobody"},
		{method: "List", token: "bad", user: "nobody"},
		{method: "Watch", code: codes.Unauthenticated},
		{method: "Watch", token: "buyer", user: "2"},
	}
	for _, tt := range tests {
		ctx := context.Background()
		if tt.token != "" {
			ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+tt.token)
		}
		out := new(healthpb.HealthCheckRequest)
		var err error
		if tt.method == "Watch" {
			var cs grpc.ClientStream
			cs, err = conn.NewStream(ctx, &grpc.StreamDesc{ServerStreams: true}, "/shop.Orders/Watch")
			if err == nil {
				_ = cs.CloseSend()
				err = cs.RecvMsg(out)
			}
			if err == nil {
				_ = cs.RecvMsg(new(healthpb.HealthCheckRequest)) // the end of the stream
			}
		} else {
			err = conn.Invoke(ctx, "/shop.Orders/"+tt.method, out, out)
		}
		if status.Code(err) != tt.code || out.GetService() != tt.user {
			t.Errorf("%s with token %q: user %q, %v; want %q, %v", tt.method, tt.token, out.GetService(), err, tt.user, tt.code)
		}
	}
	if _, err := healthpb.NewHealthClient(conn).Check(context.Background(), &healthpb.HealthCheckRequest{}); err != nil {
		t.Errorf("health check without a token: %v", err)
	}
}

func TestAuthRejectsWrongPolicy(t *testing.T) {
	t.Parallel()
	for name, opts := range map[string][]Option{
		"unknown public method": {WithAuth(tokens{}), WithPublic("/shop.Orders/list")},
		"unknown role method":   {WithAuth(tokens{}), WithRole("/shop.Orders/Remove", "admin")},
		"no role":               {WithAuth(tokens{}), WithRole("/shop.Orders/Delete")},
		"public with a role":    {WithAuth(tokens{}), WithPublic("/shop.Orders/Get"), WithRole("/shop.Orders/Get", "admin")},
		"role without auth":     {WithRole("/shop.Orders/Delete", "admin")},
	} {
		if err := newOrders(opts...).Init(context.Background()); err == nil {
			t.Errorf("%s: Init did not fail", name)
		}
	}
}
