package redb

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// lockPoll is how long ObtainWait waits between two tries.
const lockPoll = 100 * time.Millisecond

// Errors of the locks. Match them with errors.Is.
var (
	// ErrLockHeld means someone else holds the lock.
	ErrLockHeld = errors.New("redb: lock is held")
	// ErrLockLost means the lock expired before it was refreshed, and someone
	// else may hold it.
	ErrLockLost = errors.New("redb: lock is lost")
)

// Lock is a key in Redis that one process holds at a time. Get it with Obtain
// or ObtainWait:
//
//	lock, err := redb.Obtain(ctx, client, "orders:close-day", time.Minute)
//	if errors.Is(err, redb.ErrLockHeld) {
//		return nil // another replica does it
//	}
//	if err != nil {
//		return err
//	}
//	defer func() { _ = lock.Release(context.WithoutCancel(ctx)) }()
//
// It expires after its TTL, so that a process that dies does not hold it
// forever. Work that can take longer must call Refresh in time.
//
// It saves work from being done twice, and does not guarantee it: a process
// that is paused past the TTL, or a Redis that fails over to a replica, lets two
// processes hold it. Where that would break the data, let the database decide,
// with a unique key or a row lock.
type Lock struct {
	client     redis.UniversalClient
	key, token string
}

// Obtain takes the lock key for ttl, or returns ErrLockHeld at once.
func Obtain(ctx context.Context, client redis.UniversalClient, key string, ttl time.Duration) (*Lock, error) {
	if ttl < time.Millisecond { // the unit of Redis
		return nil, fmt.Errorf("redb: lock %q: ttl must be at least 1ms", key)
	}
	l := &Lock{client: client, key: key, token: rand.Text()}
	err := reserveScript.Run(ctx, client, []string{key}, l.token, ttl.Milliseconds()).Err()
	switch {
	case errors.Is(err, redis.Nil): // nobody else holds it
		return l, nil
	case err != nil:
		return nil, fmt.Errorf("redb: obtain lock %q: %w", key, err)
	}
	return nil, fmt.Errorf("%w: %q", ErrLockHeld, key)
}

// ObtainWait is Obtain that waits for the lock until ctx is done. The error then
// is both ErrLockHeld and the one of ctx. Those who wait get the lock in no
// particular order.
func ObtainWait(ctx context.Context, client redis.UniversalClient, key string, ttl time.Duration) (*Lock, error) {
	for {
		l, err := Obtain(ctx, client, key, ttl)
		if !errors.Is(err, ErrLockHeld) {
			return l, err
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("%w: %w", err, ctx.Err())
		case <-time.After(lockPoll):
		}
	}
}

// Refresh makes the lock expire ttl from now. ErrLockLost means to stop the work
// it protects.
func (l *Lock) Refresh(ctx context.Context, ttl time.Duration) error {
	if ttl < time.Millisecond {
		return fmt.Errorf("redb: lock %q: ttl must be at least 1ms", l.key)
	}
	held, err := replaceScript.Run(ctx, l.client, []string{l.key}, l.token, l.token, ttl.Milliseconds()).Bool()
	if err != nil {
		return fmt.Errorf("redb: refresh lock %q: %w", l.key, err)
	}
	if !held {
		return fmt.Errorf("%w: %q", ErrLockLost, l.key)
	}
	return nil
}

// Release gives the lock back. It never takes it from someone else, so it does
// nothing when the lock was lost. Its ctx must still be valid when the work was
// canceled: use context.WithoutCancel.
func (l *Lock) Release(ctx context.Context) error {
	if err := releaseScript.Run(ctx, l.client, []string{l.key}, l.token).Err(); err != nil {
		return fmt.Errorf("redb: release lock %q: %w", l.key, err)
	}
	return nil
}
