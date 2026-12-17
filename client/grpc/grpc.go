// Package grpcclient calls other services over gRPC. It is a module with named
// clients, one per service, from the section clients.grpc.<name>:
//
//	_ = a.Register(grpcclient.Module())
//
//	// after the app has started:
//	conn, err := grpcclient.GetClient("orders")
//	if err != nil {
//		return err
//	}
//	order, err := pb.NewOrdersClient(conn).Get(ctx, &pb.GetRequest{Id: id})
//
// A client is the connection of gRPC itself, for the generated code. Its errors
// are gRPC statuses. A gRPC server of the chassis sends a status on to its own
// caller as it is, so turn those of another service into an error of your own:
//
//	if status.Code(err) == codes.NotFound {
//		return nil, ErrOrderNotFound.Wrap(err)
//	}
//
// Every unary call has a timeout. Every call carries the x-request-id of ctx and
// the trace, makes a client span and is measured in
// rpc_client_call_duration_seconds, through the global providers. Retries and the
// circuit breaker are off until the config turns them on.
package grpcclient

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/contract"
	"github.com/bachhieu/go-micro-chassis/internal/clients"
	"github.com/bachhieu/go-micro-chassis/resilience/circuitbreaker"
)

// RequestIDKey is the metadata key that carries the request ID, the one the
// servers of the chassis read.
const RequestIDKey = "x-request-id"

// keepaliveTimeout is how long a silent connection has to answer a check.
const keepaliveTimeout = 20 * time.Second

// Errors of GetClient. Match them with errors.Is.
var (
	// ErrClientNotFound means no client of that name is configured.
	ErrClientNotFound = clients.ErrNotFound
	// ErrClientNotReady means the module has not finished Init, or has stopped.
	ErrClientNotReady = clients.ErrNotReady
)

// manager holds the clients of the process (ADR 0003).
var manager = clients.New[*grpc.ClientConn](section, "client", opener{})

// Module returns the module to register, before what uses its clients. It does
// not connect: a service that is down fails its calls, not this one.
func Module() app.Module { return manager }

// GetClient returns the connection of that name, ErrClientNotReady or
// ErrClientNotFound. Do not close it.
func GetClient(name string) (*grpc.ClientConn, error) { return manager.Client(name) }

// New returns a connection, which the caller closes. name is for the logs and the
// errors. It connects on the first call.
func New(name string, cfg ClientConfig) (*grpc.ClientConn, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	serviceConfig, err := cfg.serviceConfig()
	if err != nil {
		return nil, err
	}
	creds := credentials.NewTLS(&tls.Config{MinVersion: tls.VersionTLS12})
	if cfg.Insecure {
		creds = insecure.NewCredentials()
	}
	c := &client{name: name, timeout: cfg.Timeout, log: contract.AccessLog{Enabled: cfg.AccessLog, SlowThreshold: cfg.SlowThreshold}}
	if cfg.Breaker.FailureThreshold > 0 {
		if c.breaker, err = circuitbreaker.New(name, cfg.Breaker, circuitbreaker.WithIsFailure(isFailure)); err != nil {
			return nil, fmt.Errorf("breaker: %w", err)
		}
	}
	conn, err := grpc.NewClient(cfg.Target,
		grpc.WithTransportCredentials(creds),
		grpc.WithDefaultServiceConfig(serviceConfig),
		grpc.WithKeepaliveParams(keepalive.ClientParameters{Time: cfg.KeepaliveTime, Timeout: keepaliveTimeout}),
		grpc.WithStatsHandler(otelgrpc.NewClientHandler()),
		grpc.WithUnaryInterceptor(c.unary),
		grpc.WithStreamInterceptor(c.stream),
	)
	if err != nil {
		return nil, fmt.Errorf("target %q: %w", cfg.Target, err)
	}
	return conn, nil
}

// client holds what the interceptors of one connection need.
type client struct {
	name    string
	timeout time.Duration
	breaker *circuitbreaker.Breaker // nil when it is off
	log     contract.AccessLog
}

func (c *client) unary(ctx context.Context, method string, req, reply any, conn *grpc.ClientConn, next grpc.UnaryInvoker, opts ...grpc.CallOption) error {
	ctx, cancel := context.WithTimeout(withRequestID(ctx), c.timeout)
	defer cancel()
	call := func(ctx context.Context) error { return next(ctx, method, req, reply, conn, opts...) }

	begin := time.Now()
	var err error
	if c.breaker == nil {
		err = call(ctx)
	} else {
		err = c.breaker.Do(ctx, call)
	}
	c.log.Log(ctx, "grpc client call", false, time.Since(begin), c.attrs(method, err)...)
	return err
}

func (c *client) stream(ctx context.Context, desc *grpc.StreamDesc, conn *grpc.ClientConn, method string, next grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
	ctx = withRequestID(ctx)
	begin := time.Now()
	stream, err := next(ctx, desc, conn, method, opts...)
	c.log.Log(ctx, "grpc client stream opened", false, time.Since(begin), c.attrs(method, err)...)
	return stream, err
}

func (c *client) attrs(method string, err error) []any {
	return []any{slog.String("client", c.name), slog.String("method", method), slog.String("code", status.Code(err).String())}
}

// withRequestID adds the request ID of ctx to the call, unless it has one.
func withRequestID(ctx context.Context) context.Context {
	id := contract.RequestIDFrom(ctx)
	if md, _ := metadata.FromOutgoingContext(ctx); id == "" || len(md.Get(RequestIDKey)) > 0 {
		return ctx
	}
	return metadata.AppendToOutgoingContext(ctx, RequestIDKey, id)
}

// isFailure reports whether err counts for the breaker: the server failed, and not
// the caller.
func isFailure(err error) bool {
	switch status.Code(err) {
	case codes.Unavailable, codes.DeadlineExceeded, codes.Internal, codes.Unknown, codes.DataLoss:
		return true
	default:
		return false
	}
}

// opener creates the clients of the module.
type opener struct{}

func (opener) Open(_ context.Context, name, section string) (*grpc.ClientConn, error) {
	cfg := DefaultClientConfig()
	if err := config.UnmarshalKey(section, &cfg); err != nil {
		return nil, err
	}
	return New(name, cfg) //nolint:contextcheck // it does nothing that ctx could stop
}

// Check always succeeds: this service must stay ready when another one is down,
// or one failure would take them all down.
func (opener) Check(context.Context, *grpc.ClientConn) error { return nil }

func (opener) Close(conn *grpc.ClientConn) { _ = conn.Close() }
