//go:build integration

package redb

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/bachhieu/go-micro-chassis/idempotency"
)

func TestIntegrationIdempotencyStore(t *testing.T) {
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
	s := &idempotencyStore{client: func() (redis.UniversalClient, error) { return m.Client("cache") }}
	a, b, done := []byte("a"), []byte("b"), []byte("done\xff")

	reserve := func(value []byte, want string) {
		t.Helper()
		if got, err := s.Reserve(ctx, key, value, time.Minute); err != nil || string(got) != want {
			t.Fatalf("Reserve(%q) = %q, %v; want %q", value, got, err, want)
		}
	}
	reserve(a, "")
	reserve(a, "") // sent again by go-redis
	reserve(b, "a")

	if err := s.Replace(ctx, key, b, done, time.Hour); !errors.Is(err, idempotency.ErrReservationLost) {
		t.Errorf("Replace by another owner = %v, want ErrReservationLost", err)
	}
	if err := s.Release(ctx, key, b); err != nil {
		t.Errorf("Release by another owner = %v", err)
	}
	reserve(b, "a")

	for range 2 { // the second one is sent again by go-redis
		if err := s.Replace(ctx, key, a, done, time.Hour); err != nil {
			t.Fatalf("Replace = %v", err)
		}
	}
	if ttl := c.PTTL(ctx, key).Val(); ttl <= time.Minute || ttl > time.Hour {
		t.Errorf("ttl = %v, want about 1h", ttl)
	}
	reserve(b, string(done))

	if err := s.Release(ctx, key, done); err != nil {
		t.Fatal(err)
	}
	if err := s.Replace(ctx, key, a, done, time.Hour); !errors.Is(err, idempotency.ErrReservationLost) {
		t.Errorf("Replace of a missing key = %v, want ErrReservationLost", err)
	}

	reserve(a, "")
	if ttl := c.PTTL(ctx, key).Val(); ttl <= 0 || ttl > time.Minute {
		t.Errorf("ttl = %v, want about 1m", ttl)
	}
	_ = s.Release(ctx, key, a)
}
