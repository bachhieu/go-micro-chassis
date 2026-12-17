package redb

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/bachhieu/go-micro-chassis/logger"
)

// lockPoll is how long ObtainWait waits between two tries.
const lockPoll = 100 * time.Millisecond

// lockReleaseTimeout bounds the release at the end of Hold.
const lockReleaseTimeout = 3 * time.Second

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
//	lock, err := redb.Obtain(ctx, client, "orders:close-day", 30*time.Second)
//	if errors.Is(err, redb.ErrLockHeld) {
//		return nil // another replica does it
//	}
//	if err != nil {
//		return err
//	}
//	ctx, release := lock.Hold(ctx)
//	defer release()
//
// It expires after its TTL, so that a process that dies does not hold it
// forever. Hold refreshes it for as long as the work takes; without Hold, call
// Refresh and Release.
//
// It saves work from being done twice, and does not guarantee it: a process
// that is paused past the TTL, or a Redis that fails over to a replica, lets two
// processes hold it. Where that would break the data, let the database decide,
// with a unique key or a row lock.
type Lock struct {
	client     redis.UniversalClient
	key, token string
	ttl        time.Duration
}

// Obtain takes the lock key for ttl, or returns ErrLockHeld at once.
func Obtain(ctx context.Context, client redis.UniversalClient, key string, ttl time.Duration) (*Lock, error) {
	if ttl < time.Millisecond { // the unit of Redis
		return nil, fmt.Errorf("redb: lock %q: ttl must be at least 1ms", key)
	}
	l := &Lock{client: client, key: key, token: rand.Text(), ttl: ttl}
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

// Hold keeps the lock until release is called, which gives it back. The context
// it returns is for the work that the lock protects: it is canceled, with the
// cause ErrLockLost, when the lock is lost or Redis cannot be reached before it
// expires.
func (l *Lock) Hold(ctx context.Context) (held context.Context, release func()) {
	held, cancel := context.WithCancelCause(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		l.keep(held, cancel)
	}()
	return held, func() {
		cancel(context.Canceled)
		<-done
		ctx, stop := context.WithTimeout(context.WithoutCancel(ctx), lockReleaseTimeout)
		defer stop()
		if err := l.Release(ctx); err != nil {
			logger.Warn(ctx, "lock not released, it expires by itself", "key", l.key, "ttl", l.ttl, "err", err)
		}
	}
}

// keep refreshes the lock every third of its TTL until ctx is done. It calls
// lost when it cannot, before the lock expires.
func (l *Lock) keep(ctx context.Context, lost context.CancelCauseFunc) {
	every := l.ttl / 3
	refreshed := time.Now()
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		begin := time.Now() // the TTL counts from here at the earliest
		try, cancel := context.WithTimeout(ctx, every/2)
		err := l.Refresh(try, l.ttl)
		cancel()
		switch {
		case err == nil:
			refreshed = begin
		case errors.Is(err, ErrLockLost):
			lost(err)
			return
		case time.Since(refreshed)+every >= l.ttl: // the next try would be too late
			lost(fmt.Errorf("%w: %w", ErrLockLost, err))
			return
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
