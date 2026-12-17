package idempotency

import (
	"context"
	"errors"
	"time"
)

// ErrReservationLost is returned by Store.Replace when the key no longer holds
// the old value.
var ErrReservationLost = errors.New("idempotency: reservation lost")

// Store keeps the keys. Every method is atomic, across processes too. Values
// hold a random part, so a store that repeats a write after a network error
// recognizes its own value and reports success.
type Store interface {
	// Reserve stores value at key for ttl unless the key exists: then it
	// returns the value it holds, and nil otherwise.
	Reserve(ctx context.Context, key string, value []byte, ttl time.Duration) (existing []byte, err error)
	// Replace stores value at key for ttl if the key holds old, else it
	// returns ErrReservationLost.
	Replace(ctx context.Context, key string, old, value []byte, ttl time.Duration) error
	// Release deletes key if it holds old, else it does nothing.
	Release(ctx context.Context, key string, old []byte) error
}
