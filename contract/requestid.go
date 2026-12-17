// Package requestid holds the request ID in the request context, under one
// key for every transport.
package contract

import (
	"context"
	"crypto/rand"
	"encoding/hex"

	"github.com/bachhieu/go-micro-chassis/logger"
)

// maxLen bounds an ID sent by a client: it is copied to every log record.
const maxLen = 128

type ctxKey struct{}

// From returns the request ID in ctx, or "".

func RequestIDFrom(ctx context.Context) string {
	id, _ := ctx.Value(ctxKey{}).(string)
	return id
}

// Ensure returns ctx holding the request ID, and the ID: incoming, or a new
// one when incoming is empty or too long. Every record logged with the
// returned ctx carries it as request_id (logger.WithAttrs).
func Ensure(ctx context.Context, incoming string) (context.Context, string) {
	id := incoming
	if id == "" || len(id) > maxLen {
		var b [16]byte
		_, _ = rand.Read(b[:])
		id = hex.EncodeToString(b[:])
	}
	ctx = context.WithValue(ctx, ctxKey{}, id)
	return logger.WithAttrs(ctx, "request_id", id), id
}

func LogAccess(ctx context.Context, failed bool, msg string, attrs ...any) {
	if failed {
		logger.Error(ctx, msg, attrs...)
		return
	}
	logger.Info(ctx, msg, attrs...)
}
