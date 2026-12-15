package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/bachhieu/go-micro-chassis/database/redb"
	"github.com/bachhieu/go-micro-chassis/database/sqldb"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// Order is one order of the API.
type Order struct {
	ID        int64     `json:"id"`
	Item      string    `json:"item"`
	Quantity  int       `json:"quantity"`
	CreatedAt time.Time `json:"created_at"`
}

// storeConfig is the "orders" config section.
type storeConfig struct {
	// CacheTTL is how long a cached order is served; 0 disables the cache.
	CacheTTL time.Duration `koanf:"cache_ttl" validate:"gte=0"`
}

var errNotFound = errors.New("order not found")

// Client names in the sql and redis config sections.
const (
	dbClient    = "orders"
	cacheClient = "cache"
)

// store keeps orders in PostgreSQL and caches single orders in Redis. It is
// not a module: it gets its clients by name from the client managers, which
// the app initializes before the transports start.
type store struct {
	cfg storeConfig
	log logger.Logger
}

func (s *store) db() (*sql.DB, error) {
	db, err := sqldb.GetClient(dbClient)
	if err != nil {
		return nil, fmt.Errorf("orders store: %w", err)
	}
	return db, nil
}

// cache returns the cache, or nil when it is off or Redis is unavailable:
// the cache is optional and the store then reads the database.
func (s *store) cache() redis.UniversalClient {
	if s.cfg.CacheTTL == 0 {
		return nil
	}
	c, err := redb.GetClient(cacheClient)
	if err != nil {
		return nil
	}
	return c
}

func cacheKey(id int64) string { return "orders:order:" + strconv.FormatInt(id, 10) }

func (s *store) list(ctx context.Context) ([]Order, error) {
	db, err := s.db()
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, "SELECT id, item, quantity, created_at FROM orders ORDER BY id")
	if err != nil {
		return nil, fmt.Errorf("list orders: %w", err)
	}
	defer rows.Close()
	orders := []Order{}
	for rows.Next() {
		var o Order
		if err := rows.Scan(&o.ID, &o.Item, &o.Quantity, &o.CreatedAt); err != nil {
			return nil, fmt.Errorf("list orders: %w", err)
		}
		orders = append(orders, o)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list orders: %w", err)
	}
	return orders, nil
}

// get reads through the cache: a hit skips the database, a miss fills it.
func (s *store) get(ctx context.Context, id int64) (Order, error) {
	cache := s.cache()
	if cache != nil {
		if o, ok := s.cached(ctx, cache, id); ok {
			return o, nil
		}
	}

	db, err := s.db()
	if err != nil {
		return Order{}, err
	}
	var o Order
	err = db.QueryRowContext(ctx, "SELECT id, item, quantity, created_at FROM orders WHERE id = $1", id).
		Scan(&o.ID, &o.Item, &o.Quantity, &o.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Order{}, errNotFound
	}
	if err != nil {
		return Order{}, fmt.Errorf("get order %d: %w", id, err)
	}

	if cache != nil {
		if b, err := json.Marshal(o); err == nil {
			if err := cache.Set(ctx, cacheKey(id), b, s.cfg.CacheTTL).Err(); err != nil {
				s.log.Warn(ctx, "cache set failed", "id", id, "err", err)
			}
		}
	}
	return o, nil
}

func (s *store) cached(ctx context.Context, cache redis.UniversalClient, id int64) (Order, bool) {
	b, err := cache.Get(ctx, cacheKey(id)).Bytes()
	if err != nil {
		if !errors.Is(err, redis.Nil) {
			s.log.Warn(ctx, "cache get failed, reading the database", "id", id, "err", err)
		}
		return Order{}, false
	}
	var o Order
	if err := json.Unmarshal(b, &o); err != nil {
		return Order{}, false
	}
	return o, true
}

func (s *store) create(ctx context.Context, item string, quantity int) (Order, error) {
	db, err := s.db()
	if err != nil {
		return Order{}, err
	}
	o := Order{Item: item, Quantity: quantity}
	err = db.QueryRowContext(ctx, "INSERT INTO orders (item, quantity) VALUES ($1, $2) RETURNING id, created_at", item, quantity).
		Scan(&o.ID, &o.CreatedAt)
	if err != nil {
		return Order{}, fmt.Errorf("create order: %w", err)
	}
	return o, nil
}

// delete removes the order and its cache entry, so the cache never serves a
// deleted order.
func (s *store) delete(ctx context.Context, id int64) error {
	db, err := s.db()
	if err != nil {
		return err
	}
	res, err := db.ExecContext(ctx, "DELETE FROM orders WHERE id = $1", id)
	if err != nil {
		return fmt.Errorf("delete order %d: %w", id, err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return errNotFound
	}
	if cache := s.cache(); cache != nil {
		if err := cache.Del(ctx, cacheKey(id)).Err(); err != nil {
			s.log.Warn(ctx, "cache delete failed", "id", id, "err", err)
		}
	}
	return nil
}

// count returns the number of orders, for the report job.
func (s *store) count(ctx context.Context) (int64, error) {
	db, err := s.db()
	if err != nil {
		return 0, err
	}
	var n int64
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM orders").Scan(&n); err != nil {
		return 0, fmt.Errorf("count orders: %w", err)
	}
	return n, nil
}
