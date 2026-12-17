package scheduler

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bachhieu/go-micro-chassis/logger"
)

// A replica that dies is replaced after lockTTL+lockRetry at the latest.
const (
	lockTTL   = 10 * time.Second
	lockRetry = 5 * time.Second
)

// openRedis is how the process opens a Redis locker. The core cannot import a
// driver, so database/redb sets it.
var openRedis atomic.Pointer[func(client string) (Locker, error)]

// RegisterRedis sets how the locker of a Redis client is opened.
// redb.InstallClientManager calls it; a service does not.
func RegisterRedis(open func(client string) (Locker, error)) { openRedis.Store(&open) }

// openLocker returns the locker that cfg asks for, nil when every replica runs
// the jobs.
func openLocker(cfg Config) (Locker, error) {
	if !cfg.SingleReplica {
		return nil, nil //nolint:nilnil // a nil Locker means every replica runs the jobs
	}
	if cfg.RedisClient == "" || cfg.LockKey == "" {
		return nil, errors.New("single_replica needs redis_client and lock_key")
	}
	open := openRedis.Load()
	if open == nil {
		return nil, errors.New("redis_client is set: call redb.InstallClientManager first")
	}
	locker, err := (*open)(cfg.RedisClient)
	if err != nil {
		return nil, fmt.Errorf("redis_client: %w", err)
	}
	return locker, nil
}

// lead fires the jobs while this replica holds the lock, until Stop.
func (s *Scheduler) lead(base context.Context) {
	failed := false // the last try failed, and was logged
	for {
		held, release, err := s.locker.Obtain(base, s.cfg.LockKey, lockTTL)
		switch {
		case err == nil:
			failed = false
			s.term(held)
			if held.Err() != nil && base.Err() == nil {
				logger.Warn(base, "scheduler lost its lock, its jobs stopped here", "module", s.name, "err", context.Cause(held))
			}
			release()
		case errors.Is(err, ErrLockHeld):
			failed = false
		case !failed:
			failed = true
			logger.Warn(base, "scheduler cannot get its lock, its jobs do not run here", "module", s.name, "err", err)
		}
		t := time.NewTimer(lockRetry)
		select {
		case <-s.stop:
			t.Stop()
			return
		case <-t.C:
		}
	}
}

// term fires the jobs until the lock is lost or Stop, and waits for the runs: the
// lock must not be given back before they end.
func (s *Scheduler) term(held context.Context) {
	s.leading.Store(true)
	defer s.leading.Store(false)
	logger.Info(held, "scheduler runs the jobs of all replicas", "module", s.name)

	var loops sync.WaitGroup
	s.startLoops(held, &loops)
	loops.Wait()
	s.runs.Wait()
}
