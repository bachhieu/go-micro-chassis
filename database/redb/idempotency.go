package redb

import (
	"context"
	_ "embed" // the Lua scripts
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/bachhieu/go-micro-chassis/idempotency"
)

var (
	//go:embed scripts/reserve.lua
	reserveLua string
	//go:embed scripts/replace.lua
	replaceLua string
	//go:embed scripts/release.lua
	releaseLua string
)

// The scripts accept their own value as success: go-redis sends a command
// again when its reply was lost.
var (
	reserveScript = redis.NewScript(reserveLua)
	replaceScript = redis.NewScript(replaceLua)
	releaseScript = redis.NewScript(releaseLua)
)

// idempotencyStore keeps the keys of package idempotency in Redis. It looks the
// client up on each use: a client that is not ready yet, or was lost, is an
// error of that request only.
type idempotencyStore struct {
	client func() (redis.UniversalClient, error)
}

var _ idempotency.Store = (*idempotencyStore)(nil)

// openIdempotencyStore returns the store on the named client of the default
// manager. Redis must not evict the keys before they expire (maxmemory-policy
// noeviction), or a retry runs the handler again.
func openIdempotencyStore(name string) (idempotency.Store, error) {
	client := func() (redis.UniversalClient, error) { return GetClient(name) }
	if _, err := client(); errors.Is(err, ErrClientNotFound) {
		return nil, err
	}
	return &idempotencyStore{client: client}, nil
}

// Reserve implements idempotency.Store.
func (s *idempotencyStore) Reserve(ctx context.Context, key string, value []byte, ttl time.Duration) ([]byte, error) {
	c, err := s.client()
	if err != nil {
		return nil, err
	}
	existing, err := reserveScript.Run(ctx, c, []string{key}, value, ttl.Milliseconds()).Text()
	switch {
	case errors.Is(err, redis.Nil):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("redb: reserve idempotency key: %w", err)
	}
	return []byte(existing), nil
}

// Replace implements idempotency.Store.
func (s *idempotencyStore) Replace(ctx context.Context, key string, old, value []byte, ttl time.Duration) error {
	c, err := s.client()
	if err != nil {
		return err
	}
	replaced, err := replaceScript.Run(ctx, c, []string{key}, old, value, ttl.Milliseconds()).Bool()
	if err != nil {
		return fmt.Errorf("redb: replace idempotency key: %w", err)
	}
	if !replaced {
		return idempotency.ErrReservationLost
	}
	return nil
}

// Release implements idempotency.Store.
func (s *idempotencyStore) Release(ctx context.Context, key string, old []byte) error {
	c, err := s.client()
	if err != nil {
		return err
	}
	if err := releaseScript.Run(ctx, c, []string{key}, old).Err(); err != nil {
		return fmt.Errorf("redb: release idempotency key: %w", err)
	}
	return nil
}
