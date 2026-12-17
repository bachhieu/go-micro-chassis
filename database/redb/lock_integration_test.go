//go:build integration

package redb

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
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
