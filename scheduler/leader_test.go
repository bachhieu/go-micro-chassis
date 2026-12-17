package scheduler_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"go.opentelemetry.io/otel/attribute"

	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/scheduler"
)

var errLost = errors.New("lost")

// fakeLocker is one lock in the memory.
type fakeLocker struct {
	mu   sync.Mutex
	lose context.CancelCauseFunc // of who holds the lock, nil: free
	down bool
}

func (f *fakeLocker) Obtain(ctx context.Context, _ string, _ time.Duration) (context.Context, func(), error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case f.down:
		return nil, nil, errors.New("redis is down")
	case f.lose != nil:
		return nil, nil, scheduler.ErrLockHeld
	}
	held, cancel := context.WithCancelCause(ctx)
	f.lose = cancel
	return held, func() {
		cancel(nil)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.lose = nil
	}, nil
}

// cut takes the lock away from who holds it.
func (f *fakeLocker) cut() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lose(errLost)
}

func single() scheduler.Config {
	return scheduler.Config{SingleReplica: true, RedisClient: "cache", LockKey: "orders:jobs"}
}

// useLocker makes f the locker of the process. Tests that call it are not
// parallel.
func useLocker(f *fakeLocker) {
	scheduler.RegisterRedis(func(client string) (scheduler.Locker, error) {
		if client != "cache" {
			return nil, errors.New("no such client")
		}
		return f, nil
	})
}

func TestSingleReplicaRunsJobsOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		useLocker(&fakeLocker{})
		metrics := chassistest.NewMetrics(t)
		var n atomic.Int32
		job := func(context.Context) error { n.Add(1); return nil }
		a := newScheduler(scheduler.WithConfig(single()), scheduler.WithMeterProvider(metrics.Provider))
		b := newScheduler(scheduler.WithConfig(single()))
		_ = a.Add("tick", "* * * * *", job)
		_ = b.Add("tick", "* * * * *", job)
		stopA := start(t, a)
		synctest.Wait()
		stopB := start(t, b)

		advance(3*time.Minute + time.Second)
		if n.Load() != 3 || stats(t, a, "tick").Runs != 3 {
			t.Errorf("ran %d times, %d by the first replica; want 3 and 3", n.Load(), stats(t, a, "tick").Runs)
		}
		leader := attribute.String("scheduler", "jobs")
		if v, ok := metrics.Value(t, "chassis.scheduler.leader", leader); !ok || v != 1 {
			t.Errorf("leader = %v, %v; want 1", v, ok)
		}

		if err := stopA(context.Background()); err != nil {
			t.Fatal(err)
		}
		advance(time.Minute)
		if got := stats(t, b, "tick").Runs; got != 1 {
			t.Errorf("the second replica ran %d times after the first stopped, want 1", got)
		}
		_ = stopB(context.Background())
	})
}

func TestLostLockCancelsRuns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fakeLocker{}
		useLocker(f)
		var cause atomic.Value
		s := newScheduler(scheduler.WithConfig(single()))
		_ = s.Add("long", "@every 1m", func(ctx context.Context) error {
			<-ctx.Done()
			cause.Store(context.Cause(ctx))
			return nil
		})
		stop := start(t, s)
		advance(time.Minute + time.Second)
		f.cut()
		synctest.Wait()
		if err, _ := cause.Load().(error); !errors.Is(err, errLost) {
			t.Errorf("cause of the run = %v, want errLost", cause.Load())
		}
		advance(2 * time.Minute) // it got the lock again and runs again
		if got := stats(t, s, "long").Runs; got != 2 {
			t.Errorf("runs = %d, want 2", got)
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := stop(ctx); err != nil {
			t.Fatal(err)
		}
	})
}

func TestNoLockNoRuns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		useLocker(&fakeLocker{down: true})
		s := newScheduler(scheduler.WithConfig(single()))
		_ = s.Add("tick", "@every 1m", func(context.Context) error { return nil })
		stop := start(t, s)
		advance(5 * time.Minute)
		if got := stats(t, s, "tick").Runs; got != 0 {
			t.Errorf("runs = %d without the lock, want 0", got)
		}
		_ = stop(context.Background())
	})
}

func TestSingleReplicaConfig(t *testing.T) {
	useLocker(&fakeLocker{})
	for name, cfg := range map[string]scheduler.Config{
		"no client":      {SingleReplica: true, LockKey: "k"},
		"no key":         {SingleReplica: true, RedisClient: "cache"},
		"unknown client": {SingleReplica: true, RedisClient: "other", LockKey: "k"},
	} {
		if err := newScheduler(scheduler.WithConfig(cfg)).Init(context.Background()); err == nil {
			t.Errorf("%s: Init did not fail", name)
		}
	}
}
