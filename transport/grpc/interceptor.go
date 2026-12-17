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

	"github.com/bachhieu/go-micro-chassis/contract"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// RequestIDKey is the metadata key that carries the request ID.
const RequestIDKey = "x-request-id"

// withRequestID keeps the x-request-id of the call, or makes a new one,
// stores it in ctx and sends it back as header metadata. Records logged
// with that ctx carry it as request_id.
func withRequestID(ctx context.Context) context.Context {
	var incoming string
	if v := metadata.ValueFromIncomingContext(ctx, RequestIDKey); len(v) > 0 {
		incoming = v[0]
	}
	ctx, id := contract.Ensure(ctx, incoming)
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

// reflectionPrefix starts the methods of every version of reflection.
const reflectionPrefix = "/grpc.reflection."

func logCall(ctx context.Context, log contract.AccessLog, method string, begin time.Time, err error) {
	if strings.HasPrefix(method, healthPrefix) {
		return
	}
	code := status.Code(err)
	failed := code == codes.Internal || code == codes.Unknown || code == codes.DataLoss || code == codes.Unavailable
	log.Log(ctx, "grpc call", failed, time.Since(begin),
		slog.String("method", method),
		slog.String("code", code.String()),
	)
}

func unaryAccessLog(log contract.AccessLog) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
		begin := time.Now()
		resp, err := next(ctx, req)
		logCall(ctx, log, info.FullMethod, begin, err)
		return resp, err
	}
}

func streamAccessLog(log contract.AccessLog) grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, next grpc.StreamHandler) error {
		begin := time.Now()
		err := next(srv, ss)
		logCall(ss.Context(), log, info.FullMethod, begin, err)
		return err
	}
}

// recovered turns a panic into an Internal error and logs it with its
// stack. The stack is never sent to the client.
func recovered(ctx context.Context, method string, rec any) error {
	logger.Error(ctx, "grpc handler panic",
		"method", method,
		"panic", rec,
		"stack", string(debug.Stack()),
		"request_id", contract.RequestIDFrom(ctx),
	)
	return status.Error(codes.Internal, "internal error") //nolint:wrapcheck // gRPC status errors are sent as is
}

func unaryRecover(ctx context.Context, req any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (resp any, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			resp, err = nil, recovered(ctx, info.FullMethod, rec)
		}
	}()
	return next(ctx, req)
}

func streamRecover(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, next grpc.StreamHandler) (err error) {
	defer func() {
		if rec := recover(); rec != nil {
			err = recovered(ss.Context(), info.FullMethod, rec)
		}
	}()
	return next(srv, ss)
}

func statusNotFound(service string) error {
	return status.Errorf(codes.NotFound, "unknown service %q", service)
}
