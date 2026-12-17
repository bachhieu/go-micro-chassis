package redb

import (
	"context"
	"errors"
	"time"

	"github.com/bachhieu/go-micro-chassis/scheduler"
)

// schedulerLocker keeps the locks of package scheduler in Redis. It looks the
// client up on each use: a client that is not ready yet is an error of that try
// only.
type schedulerLocker struct{ client string }

var _ scheduler.Locker = schedulerLocker{}

// openSchedulerLocker returns the locker on the named client of the default
// manager.
func openSchedulerLocker(name string) (scheduler.Locker, error) {
	if _, err := GetClient(name); errors.Is(err, ErrClientNotFound) {
		return nil, err
	}
	return schedulerLocker{client: name}, nil
}

// Obtain implements scheduler.Locker.
func (s schedulerLocker) Obtain(ctx context.Context, key string, ttl time.Duration) (context.Context, func(), error) {
	c, err := GetClient(s.client)
	if err != nil {
		return nil, nil, err
	}
	lock, err := Obtain(ctx, c, key, ttl)
	if errors.Is(err, ErrLockHeld) {
		return nil, nil, scheduler.ErrLockHeld
	}
	if err != nil {
		return nil, nil, err
	}
	held, release := lock.Hold(ctx)
	return held, release, nil
}
