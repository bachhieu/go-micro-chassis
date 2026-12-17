package scheduler

import (
	"context"
	"errors"
	"time"
)

// ErrLockHeld is returned by Locker.Obtain when another replica holds the lock.
var ErrLockHeld = errors.New("scheduler: lock is held")

// Locker gives a lock to one replica at a time.
type Locker interface {
	// Obtain takes the lock key, or returns ErrLockHeld at once. It keeps the
	// lock until release is called; if this replica dies, the lock is free after
	// ttl. held is derived from ctx and canceled when the lock is lost.
	Obtain(ctx context.Context, key string, ttl time.Duration) (held context.Context, release func(), err error)
}
