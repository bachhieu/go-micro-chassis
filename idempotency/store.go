package idempotency

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/bachhieu/go-micro-chassis/database/memdb"
)

// openRedis is how the process opens a Redis store. The core cannot import a
// driver, so database/redb sets it.
var openRedis atomic.Pointer[func(client string) (Store, error)]

// RegisterRedis sets how the store of a Redis client is opened.
// redb.InstallClientManager calls it; a service does not.
func RegisterRedis(open func(client string) (Store, error)) { openRedis.Store(&open) }

// openStore returns the store that cfg asks for. It never falls back from
// Redis to the memory: replicas would stop seeing each other's keys.
func openStore(cfg Config) (Store, error) {
	if cfg.RedisClient == "" {
		return memoryStore{db: memdb.New(cfg.MemoryMaxBytes)}, nil
	}
	open := openRedis.Load()
	if open == nil {
		return nil, errors.New("redis_client is set: call redb.InstallClientManager first")
	}
	store, err := (*open)(cfg.RedisClient)
	if err != nil {
		return nil, fmt.Errorf("redis_client: %w", err)
	}
	return store, nil
}

// memoryStore keeps the keys in the process.
type memoryStore struct{ db *memdb.DB }

func (s memoryStore) Reserve(_ context.Context, key string, value []byte, ttl time.Duration) ([]byte, error) {
	return s.db.SetIfAbsent(key, value, ttl) //nolint:wrapcheck // wrapped by Begin
}

func (s memoryStore) Replace(_ context.Context, key string, old, value []byte, ttl time.Duration) error {
	ok, err := s.db.CompareAndSwap(key, old, value, ttl)
	if err == nil && !ok {
		err = ErrReservationLost
	}
	return err //nolint:wrapcheck // logged by Finish
}

func (s memoryStore) Release(_ context.Context, key string, old []byte) error {
	s.db.CompareAndDelete(key, old)
	return nil
}
