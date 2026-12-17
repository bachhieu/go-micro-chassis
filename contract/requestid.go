package contract

import (
	"context"
	"crypto/rand"
	"encoding/hex"

	"github.com/bachhieu/go-micro-chassis/logger"
)

// maxRequestIDLen bounds an ID sent by a client: it is copied to every log record.
const maxRequestIDLen = 128

type requestIDKey struct{}

// RequestIDFrom returns the request ID of the request in ctx, or "".
func RequestIDFrom(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey{}).(string)
	return id
}

// Ensure returns ctx holding the request ID, and the ID: incoming, or a new
// one when incoming is empty or too long. Every record logged with the
// returned ctx carries it as request_id (logger.WithAttrs).
func Ensure(ctx context.Context, incoming string) (context.Context, string) {
	id := incoming
	if id == "" || len(id) > maxRequestIDLen {
		var b [16]byte
		_, _ = rand.Read(b[:])
		id = hex.EncodeToString(b[:])
	}
	ctx = context.WithValue(ctx, requestIDKey{}, id)
	return logger.WithAttrs(ctx, "request_id", id), id
}

// LogAccess logs the access record of a request: at error when it failed on
// the server side, else at info.
func LogAccess(ctx context.Context, failed bool, msg string, attrs ...any) {
	if failed {
		logger.Error(ctx, msg, attrs...)
		return
	}
	logger.Info(ctx, msg, attrs...)
}
