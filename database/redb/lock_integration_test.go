//go:build integration

package redb

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bachhieu/go-micro-chassis/scheduler"
)

func TestIntegrationLock(t *testing.T) {
	ctx := context.Background()
	m := NewManager(WithConfig(integrationConfig(t)))
	if err := m.Init(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Stop(ctx) })
	c, err := m.Client("cache")
	if err != nil {
		t.Fatal(err)
	}
	key := uniqueKey(t)
	t.Cleanup(func() { _ = c.Del(ctx, key).Err() })

	first, err := Obtain(ctx, c, key, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Obtain(ctx, c, key, time.Minute); !errors.Is(err, ErrLockHeld) {
		t.Errorf("second Obtain = %v, want ErrLockHeld", err)
	}
	short, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancel()
	if _, err := ObtainWait(short, c, key, time.Minute); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("ObtainWait on a held lock = %v, want DeadlineExceeded", err)
	}
	if err := first.Refresh(ctx, time.Hour); err != nil {
		t.Errorf("Refresh = %v", err)
	}
	if ttl := c.PTTL(ctx, key).Val(); ttl <= time.Minute || ttl > time.Hour {
		t.Errorf("ttl = %v, want about 1h", ttl)
	}

	// Its time runs out and another process takes it.
	if err := c.Del(ctx, key).Err(); err != nil {
		t.Fatal(err)
	}
	second, err := Obtain(ctx, c, key, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Refresh(ctx, time.Minute); !errors.Is(err, ErrLockLost) {
		t.Errorf("Refresh of a lost lock = %v, want ErrLockLost", err)
	}
	if err := first.Release(ctx); err != nil {
		t.Errorf("Release of a lost lock = %v", err)
	}
	if err := second.Refresh(ctx, time.Minute); err != nil {
		t.Errorf("the first owner released the lock of the second: %v", err)
	}
	if err := second.Release(ctx); err != nil {
		t.Errorf("Release = %v", err)
	}
	if n := c.Exists(ctx, key).Val(); n != 0 {
		t.Error("the key is left after Release")
	}

	// Many wait for it: one holds it at a time, and each gets its turn.
	var holders atomic.Int32
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			l, err := ObtainWait(ctx, c, key, time.Minute)
			if err != nil {
				t.Errorf("ObtainWait = %v", err)
				return
			}
			if holders.Add(1) != 1 {
				t.Error("two hold the lock at once")
			}
			holders.Add(-1)
			if err := l.Release(ctx); err != nil {
				t.Errorf("Release = %v", err)
			}
		})
	}
	wg.Wait()
}

func TestIntegrationHoldKeepsLock(t *testing.T) {
	ctx := context.Background()
	m := NewManager(WithConfig(integrationConfig(t)))
	if err := m.Init(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Stop(ctx) })
	c, err := m.Client("cache")
	if err != nil {
		t.Fatal(err)
	}
	key := uniqueKey(t)
	t.Cleanup(func() { _ = c.Del(ctx, key).Err() })

	const ttl = 600 * time.Millisecond
	lock, err := Obtain(ctx, c, key, ttl)
	if err != nil {
		t.Fatal(err)
	}
	held, release := lock.Hold(ctx)
	select {
	case <-held.Done():
		t.Fatalf("lost the lock: %v", context.Cause(held))
	case <-time.After(3 * ttl):
	}
	if _, err := Obtain(ctx, c, key, ttl); !errors.Is(err, ErrLockHeld) {
		t.Errorf("Obtain after 3 TTLs = %v, want ErrLockHeld", err)
	}
	release()
	release() // does no harm
	if n := c.Exists(ctx, key).Val(); n != 0 || held.Err() == nil {
		t.Errorf("after release: key exists = %d, held.Err = %v", n, held.Err())
	}

	lock, err = Obtain(ctx, c, key, ttl)
	if err != nil {
		t.Fatal(err)
	}
	held, release = lock.Hold(ctx)
	defer release()
	if err := c.Set(ctx, key, "another", time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-held.Done():
		if !errors.Is(context.Cause(held), ErrLockLost) {
			t.Errorf("cause = %v, want ErrLockLost", context.Cause(held))
		}
	case <-time.After(5 * time.Second):
		t.Error("the context lives on after the lock was lost")
	}
}

// TestIntegrationSchedulerRunsInOneReplica replaces the default manager: not
// parallel.
func TestIntegrationSchedulerRunsInOneReplica(t *testing.T) {
	ctx := context.Background()
	t.Cleanup(ReplaceDefault(nil))
	m, err := InstallClientManager(WithConfig(integrationConfig(t)))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Init(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Stop(ctx) })

	cfg := scheduler.Config{SingleReplica: true, RedisClient: "cache", LockKey: uniqueKey(t)}
	var replicas []*scheduler.Scheduler
	var wg sync.WaitGroup
	for range 3 {
		s := scheduler.New("jobs", scheduler.WithConfig(cfg))
		if err := s.Add("tick", "@every 1s", func(context.Context) error { return nil }); err != nil {
			t.Fatal(err)
		}
		if err := s.Init(ctx); err != nil {
			t.Fatal(err)
		}
		wg.Go(func() { _ = s.Start(ctx, func() {}) })
		replicas = append(replicas, s)
	}
	time.Sleep(3500 * time.Millisecond)
	active := -1
	for i, s := range replicas {
		if st, _ := s.Stats("tick"); st.Runs > 0 {
			if active >= 0 {
				t.Error("two replicas ran the job")
			}
			active = i
		}
	}
	if active < 0 {
		t.Fatal("no replica ran the job")
	}

	_ = replicas[active].Stop(ctx)
	time.Sleep(7 * time.Second) // the others try every 5s
	took := 0
	for i, s := range replicas {
		if st, _ := s.Stats("tick"); i != active && st.Runs > 0 {
			took++
		}
	}
	if took != 1 {
		t.Errorf("%d replicas took over, want 1", took)
	}
	for _, s := range replicas {
		_ = s.Stop(ctx)
	}
	wg.Wait()
}
