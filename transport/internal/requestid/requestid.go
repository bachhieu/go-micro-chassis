// Package requestid holds the request ID in the request context, under one
// key for every transport.
package requestid

import (
	"context"
	"crypto/rand"
	"encoding/hex"
)

// maxLen bounds an ID sent by a client: it is copied to every log record.
const maxLen = 128

type ctxKey struct{}

// From returns the request ID in ctx, or "".
func From(ctx context.Context) string {
	id, _ := ctx.Value(ctxKey{}).(string)
	return id
}

// Ensure returns ctx holding the request ID, and the ID: incoming, or a new
// one when incoming is empty or too long.
func Ensure(ctx context.Context, incoming string) (context.Context, string) {
	id := incoming
	if id == "" || len(id) > maxLen {
		var b [16]byte
		_, _ = rand.Read(b[:])
		id = hex.EncodeToString(b[:])
	}
	return context.WithValue(ctx, ctxKey{}, id), id
}
