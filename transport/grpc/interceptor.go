package grpcserver

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"runtime/debug"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/bachhieu/go-micro-chassis/logger"
)

// RequestIDKey is the metadata key that carries the request ID.
const RequestIDKey = "x-request-id"

type requestIDCtxKey struct{}

// RequestIDFrom returns the request ID of the call in ctx, or "".
func RequestIDFrom(ctx context.Context) string {
	id, _ := ctx.Value(requestIDCtxKey{}).(string)
	return id
}

// withRequestID keeps the x-request-id of the call, or makes a new one,
// stores it in ctx and sends it back as header metadata.
func withRequestID(ctx context.Context) context.Context {
	var id string
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		if v := md.Get(RequestIDKey); len(v) > 0 && v[0] != "" && len(v[0]) <= 128 {
			id = v[0]
		}
	}
	if id == "" {
		var b [16]byte
		_, _ = rand.Read(b[:])
		id = hex.EncodeToString(b[:])
	}
	_ = grpc.SetHeader(ctx, metadata.Pairs(RequestIDKey, id))
	return context.WithValue(ctx, requestIDCtxKey{}, id)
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
	level := slog.LevelInfo
	switch code {
	case codes.Internal, codes.Unknown, codes.DataLoss, codes.Unavailable:
		level = slog.LevelError
	}
	logAt(ctx, log, level, "grpc call",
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

// logAt logs at info, or error when level is error or above.
func logAt(ctx context.Context, log logger.Logger, level slog.Level, msg string, attrs ...any) {
	if level >= slog.LevelError {
		log.Error(ctx, msg, attrs...)
		return
	}
	log.Info(ctx, msg, attrs...)
}
