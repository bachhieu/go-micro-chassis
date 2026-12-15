// Command examples installs the Redis client manager as an optional module,
// sets and reads a key through GetClient and shuts down. Without Redis on
// 127.0.0.1:6379 the app runs degraded and GetClient reports the client is
// not ready.
//
//	go run ./database/redb/examples
package main

import (
	"context"
	"os"
	"time"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/database/redb"
	"github.com/bachhieu/go-micro-chassis/logger"
)

func main() {
	if _, ok := os.LookupEnv("ORDERS_REDIS_PASSWORD"); !ok { // the platform sets it in production
		_ = os.Setenv("ORDERS_REDIS_PASSWORD", "")
	}
	config.MustInit(config.WithFile("database/redb/examples/config.yaml"))
	log := logger.Default()

	rc, err := redb.InstallClientManager()
	if err != nil {
		log.Error(context.Background(), "install", "err", err)
		return
	}
	a := app.New(app.WithName("orders"), app.WithBanner(false))
	_ = a.RegisterOptional(rc) // a cache: the app runs degraded without it

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	<-a.Running()

	cache(context.Background())
	log.Info(context.Background(), "health", "status", a.Health(context.Background()).Status)
	cancel() // as SIGTERM
	log.Info(context.Background(), "run returned", "err", <-done)
}

// cache is what a handler does: get the client by name, then use it.
func cache(ctx context.Context) {
	c, err := redb.GetClient("cache")
	if err != nil {
		logger.Default().Warn(ctx, "cache unavailable", "err", err)
		return
	}
	if err := c.Set(ctx, "greeting", "hello", time.Minute).Err(); err != nil {
		logger.Default().Error(ctx, "set", "err", err)
		return
	}
	val, err := c.Get(ctx, "greeting").Result()
	logger.Default().Info(ctx, "get", "greeting", val, "err", err)
}
