package redb

import (
	"context"
	"errors"
	"testing"
	"time"
)

// What the locks do in Redis is in lock_integration_test.go.

func TestLockRefusesShortTTL(t *testing.T) {
	t.Parallel()
	for _, ttl := range []time.Duration{0, -time.Second, time.Microsecond} {
		if _, err := Obtain(context.Background(), nil, "k", ttl); err == nil {
			t.Errorf("Obtain with ttl %v did not fail", ttl)
		}
		if err := (&Lock{key: "k"}).Refresh(context.Background(), ttl); err == nil {
			t.Errorf("Refresh with ttl %v did not fail", ttl)
		}
	}
}

func TestObtainReturnsRedisError(t *testing.T) {
	t.Parallel()
	m := NewManager(WithConfig(clients("cache")))
	m.dialer = newFakeRedis(t).dial
	if err := m.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Stop(context.Background()) })
	c, err := m.Client("cache")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ObtainWait(ctx, c, "k", time.Second); !errors.Is(err, context.Canceled) || errors.Is(err, ErrLockHeld) {
		t.Errorf("ObtainWait = %v, want only context.Canceled", err)
	}
}
