package grpcserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/bachhieu/go-micro-chassis/contract"
)

var errOrderNotFound = contract.NotFound(404301, "order not found")

// TestToStatus replaces the logger of the process: not parallel.
func TestToStatus(t *testing.T) {
	var logs strings.Builder
	useLogger(t, slog.New(slog.NewTextHandler(&logs, nil)))

	tests := map[string]struct {
		err     error
		code    codes.Code
		message string
		reason  string
		logged  bool
	}{
		"contract error": {err: fmt.Errorf("get: %w", errOrderNotFound), code: codes.NotFound, message: "order not found", reason: "404301"},
		"gRPC status":    {err: status.Error(codes.DataLoss, "lost"), code: codes.DataLoss, message: "lost"},
		"cancelled":      {err: context.Canceled, code: codes.Canceled, message: "context canceled"},
		"deadline":       {err: context.DeadlineExceeded, code: codes.DeadlineExceeded, message: "timeout", reason: "504000", logged: true},
		"other error":    {err: errors.New("sql: secret"), code: codes.Internal, message: "internal server error", reason: "500000", logged: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			logs.Reset()
			st := status.Convert(toStatus(context.Background(), "/orders/Get", tt.err))
			if st.Code() != tt.code || st.Message() != tt.message {
				t.Errorf("got %v %q, want %v %q", st.Code(), st.Message(), tt.code, tt.message)
			}
			var reason string
			for _, d := range st.Details() {
				if info, ok := d.(*errdetails.ErrorInfo); ok {
					reason = info.GetReason()
				}
			}
			if reason != tt.reason {
				t.Errorf("reason = %q, want %q", reason, tt.reason)
			}
			if got := strings.Contains(logs.String(), tt.err.Error()); got != tt.logged {
				t.Errorf("cause logged = %v, want %v: %s", got, tt.logged, logs.String())
			}
		})
	}
	if err := toStatus(context.Background(), "/orders/Get", nil); err != nil {
		t.Errorf("toStatus(nil) = %v", err)
	}
}

func TestEveryKindHasACode(t *testing.T) {
	t.Parallel()

	for _, e := range []*contract.Error{
		contract.ErrInvalidArgument, contract.ErrUnauthorized, contract.ErrForbidden, contract.ErrNotFound,
		contract.ErrConflict, contract.ErrTooManyRequests, contract.ErrInternal, contract.ErrUnavailable, contract.ErrTimeout,
	} {
		if _, ok := grpcCodes[e.Kind()]; !ok {
			t.Errorf("no gRPC code for kind %d", e.Kind())
		}
	}
}

// TestServerUsesContract checks that a running server has the interceptor.
func TestServerUsesContract(t *testing.T) {
	t.Parallel()

	svc := &testService{err: errOrderNotFound}
	conn := start(t, newTestServer(svc))
	if err := invoke(context.Background(), conn, "Fail"); status.Code(err) != codes.NotFound || status.Convert(err).Message() != "order not found" {
		t.Errorf("Fail = %v, want NotFound", err)
	}
}
