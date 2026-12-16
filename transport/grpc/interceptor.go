package grpcserver

import (
	"context"
	"log/slog"
	"runtime/debug"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/bachhieu/go-micro-chassis/logger"
	"github.com/bachhieu/go-micro-chassis/transport/internal/netserver"
	"github.com/bachhieu/go-micro-chassis/transport/internal/requestid"
)

// RequestIDKey is the metadata key that carries the request ID.
const RequestIDKey = "x-request-id"

// RequestIDFrom returns the request ID of the call in ctx, or "".
func RequestIDFrom(ctx context.Context) string {
	return requestid.From(ctx)
}

// withRequestID keeps the x-request-id of the call, or makes a new one,
// stores it in ctx and sends it back as header metadata. Records logged
// with that ctx carry it as request_id.
func withRequestID(ctx context.Context) context.Context {
	var incoming string
	if v := metadata.ValueFromIncomingContext(ctx, RequestIDKey); len(v) > 0 {
		incoming = v[0]
	}
	ctx, id := requestid.Ensure(ctx, incoming)
	_ = grpc.SetHeader(ctx, metadata.Pairs(RequestIDKey, id))
	return ctx
}

func unaryRequestID(ctx context.Context, req any, _ *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
	return next(withRequestID(ctx), req)
}

func streamRequestID(srv any, ss grpc.ServerStream, _ *grpc.StreamServerInfo, next grpc.StreamHandler) error {
	return next(srv, &ctxStream{ServerStream: ss, ctx: withRequestID(ss.Context())})
}

// ctxStream is a ServerStream with another context.
type ctxStream struct {
	grpc.ServerStream
	ctx context.Context //nolint:containedctx // the stream's context, as grpc.ServerStream exposes it
}

func (s *ctxStream) Context() context.Context { return s.ctx }

// healthPrefix is the method prefix of grpc.health.v1: probes are not
// access-logged.
const healthPrefix = "/grpc.health.v1.Health/"

func logCall(ctx context.Context, log logger.Logger, method string, begin time.Time, err error) {
	if strings.HasPrefix(method, healthPrefix) {
		return
	}
	code := status.Code(err)
	failed := code == codes.Internal || code == codes.Unknown || code == codes.DataLoss || code == codes.Unavailable
	netserver.LogAccess(ctx, log, failed, "grpc call",
		slog.String("method", method),
		slog.String("code", code.String()),
		slog.Duration("duration", time.Since(begin)),
		slog.String("request_id", RequestIDFrom(ctx)),
	)
}

func unaryAccessLog(log logger.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
		begin := time.Now()
		resp, err := next(ctx, req)
		logCall(ctx, log, info.FullMethod, begin, err)
		return resp, err
	}
}

func streamAccessLog(log logger.Logger) grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, next grpc.StreamHandler) error {
		begin := time.Now()
		err := next(srv, ss)
		logCall(ss.Context(), log, info.FullMethod, begin, err)
		return err
	}
}

// recovered turns a panic into an Internal error and logs it with its
// stack. The stack is never sent to the client.
func recovered(ctx context.Context, log logger.Logger, method string, rec any) error {
	log.Error(ctx, "grpc handler panic",
		"method", method,
		"panic", rec,
		"stack", string(debug.Stack()),
		"request_id", RequestIDFrom(ctx),
	)
	return status.Error(codes.Internal, "internal error") //nolint:wrapcheck // gRPC status errors are sent as is
}

func unaryRecover(log logger.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (resp any, err error) {
		defer func() {
			if rec := recover(); rec != nil {
				resp, err = nil, recovered(ctx, log, info.FullMethod, rec)
			}
		}()
		return next(ctx, req)
	}
}

func streamRecover(log logger.Logger) grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, next grpc.StreamHandler) (err error) {
		defer func() {
			if rec := recover(); rec != nil {
				err = recovered(ss.Context(), log, info.FullMethod, rec)
			}
		}()
		return next(srv, ss)
	}
}

func statusNotFound(service string) error {
	return status.Errorf(codes.NotFound, "unknown service %q", service)
}
