package main

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// Order is one order of the API.
type Order struct {
	ID        int       `json:"id"`
	Item      string    `json:"item"`
	Quantity  int       `json:"quantity"`
	CreatedAt time.Time `json:"created_at"`
}

// storeConfig is the "store" config section.
type storeConfig struct {
	// Seed adds a few orders at start.
	Seed bool `koanf:"seed"`
	// MaxOrders caps the number of orders kept.
	MaxOrders int `koanf:"max_orders" validate:"gte=1"`
}

var (
	errNotFound = errors.New("order not found")
	errFull     = errors.New("store is full")
)

// store is an in-memory order store. It is an infrastructure module: a real
// service would open a database in Init and close it in Stop.
type store struct {
	cfg storeConfig

	mu     sync.Mutex
	nextID int
	orders map[int]Order
}

func (*store) Name() string { return "store" }

// Init reads the "store" section and prepares the data.
func (s *store) Init(ctx context.Context) error {
	s.cfg = storeConfig{Seed: true, MaxOrders: 100}
	if err := config.UnmarshalKey("store", &s.cfg); err != nil && !errors.Is(err, config.ErrNotInitialized) {
		return err
	}
	s.orders = map[int]Order{}
	if s.cfg.Seed {
		for _, item := range []string{"coffee", "tea"} {
			_, _ = s.create(item, 1)
		}
	}
	logger.Default().Info(ctx, "store ready", "orders", len(s.orders), "max_orders", s.cfg.MaxOrders)
	return nil
}

// Check is the health check of the store, run for the readiness probe. A
// real store would ping its database.
func (s *store) Check(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.orders) >= s.cfg.MaxOrders {
		return errFull
	}
	return nil
}

// Start has no background work: it returns at once and the store counts
// as ready.
func (*store) Start(context.Context, func()) error { return nil }

// Stop would flush and close the database.
func (s *store) Stop(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	logger.Default().Info(ctx, "store closed", "orders", len(s.orders))
	return nil
}

func (s *store) list() []Order {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Order, 0, len(s.orders))
	for _, o := range s.orders {
		out = append(out, o)
	}
	slices.SortFunc(out, func(a, b Order) int { return cmp.Compare(a.ID, b.ID) })
	return out
}

func (s *store) get(id int) (Order, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o, ok := s.orders[id]
	if !ok {
		return Order{}, errNotFound
	}
	return o, nil
}

func (s *store) create(item string, quantity int) (Order, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.orders) >= s.cfg.MaxOrders {
		return Order{}, errFull
	}
	s.nextID++
	o := Order{ID: s.nextID, Item: item, Quantity: quantity, CreatedAt: time.Now().UTC()}
	s.orders[o.ID] = o
	return o, nil
}

func (s *store) delete(id int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.orders[id]; !ok {
		return errNotFound
	}
	delete(s.orders, id)
	return nil
}
