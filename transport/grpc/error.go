package grpcserver

import (
	"context"
	"errors"
	"strconv"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/bachhieu/go-micro-chassis/contract"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// grpcCodes is the gRPC code of each kind of contract.Error.
var grpcCodes = map[contract.Kind]codes.Code{
	contract.KindInvalidArgument: codes.InvalidArgument,
	contract.KindUnauthorized:    codes.Unauthenticated,
	contract.KindForbidden:       codes.PermissionDenied,
	contract.KindNotFound:        codes.NotFound,
	contract.KindConflict:        codes.AlreadyExists,
	contract.KindTooManyRequests: codes.ResourceExhausted,
	contract.KindInternal:        codes.Internal,
	contract.KindUnavailable:     codes.Unavailable,
	contract.KindTimeout:         codes.DeadlineExceeded,
}

// toStatus turns the error of a handler into a gRPC status: the gRPC code of
// its kind, its message, and its code as the reason of an ErrorInfo detail. A
// gRPC status stays as it is. For any other error the client only sees
// contract.ErrInternal. Errors of the server are logged with their cause.
func toStatus(ctx context.Context, method string, err error) error {
	if err == nil {
		return nil
	}
	var ce *contract.Error
	if !errors.As(err, &ce) {
		if _, ok := status.FromError(err); ok {
			return err
		}
		if errors.Is(err, context.Canceled) {
			return status.FromContextError(err).Err() //nolint:wrapcheck // gRPC status errors are sent as is
		}
	}
	e := contract.From(err)
	if e.Kind() >= contract.KindInternal {
		logger.Error(ctx, "grpc call failed", "method", method, "error", err)
	}
	st := status.New(grpcCodes[e.Kind()], e.Message)
	if d, derr := st.WithDetails(&errdetails.ErrorInfo{Reason: strconv.Itoa(e.Code)}); derr == nil {
		st = d
	}
	return st.Err() //nolint:wrapcheck // gRPC status errors are sent as is
}

func unaryError(ctx context.Context, req any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
	resp, err := next(ctx, req)
	return resp, toStatus(ctx, info.FullMethod, err)
}

func streamError(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, next grpc.StreamHandler) error {
	return toStatus(ss.Context(), info.FullMethod, next(srv, ss))
}
