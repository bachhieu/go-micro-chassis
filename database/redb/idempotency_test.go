package redb

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/idempotency"
)

// TestInstalledManagerServesIdempotency replaces the process config and the
// default manager: not parallel.
func TestInstalledManagerServesIdempotency(t *testing.T) {
	t.Cleanup(ReplaceDefault(nil))
	m, err := InstallClientManager(WithConfig(clients("cache")))
	if err != nil {
		t.Fatal(err)
	}
	m.dialer = newFakeRedis(t).dial
	if err := m.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Stop(context.Background()) }()

	for client, ok := range map[string]bool{"cache": true, "other": false} {
		c, err := config.New(config.WithOverrides(map[string]any{"idempotency": map[string]any{
			"enabled": true, "redis_client": client, "routes": map[string]any{"required": []any{"POST /orders"}},
		}}))
		if err != nil {
			t.Fatal(err)
		}
		restore := config.ReplaceCfg(c)
		_, err = idempotency.Load(context.Background(), "http")
		restore()
		if (err == nil) != ok || !ok && !errors.Is(err, ErrClientNotFound) {
			t.Errorf("redis_client %s: Load = %v, want ok = %v", client, err, ok)
		}
	}
}

func TestIdempotencyStoreBeforeInitIsNotReady(t *testing.T) {
	t.Cleanup(ReplaceDefault(NewManager(WithConfig(clients("cache")))))
	s, err := openIdempotencyStore("cache")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := s.Reserve(ctx, "k", []byte("a"), time.Minute); !errors.Is(err, ErrClientNotReady) {
		t.Errorf("Reserve = %v, want ErrClientNotReady", err)
	}
	if err := s.Replace(ctx, "k", []byte("a"), []byte("b"), time.Minute); !errors.Is(err, ErrClientNotReady) {
		t.Errorf("Replace = %v, want ErrClientNotReady", err)
	}
	if err := s.Release(ctx, "k", []byte("a")); !errors.Is(err, ErrClientNotReady) {
		t.Errorf("Release = %v, want ErrClientNotReady", err)
	}
}
