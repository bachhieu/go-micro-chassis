// Command examples installs the SQL client manager, runs a query
// through GetClient and shuts down. Without a database at ORDERS_DB_DSN
// (default postgres://app:app@127.0.0.1:5432/orders) startup fails and the
// error is logged.
//
//	go run ./database/sqldb/examples
package main

import (
	"context"
	"os"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/database/sqldb"
	"github.com/bachhieu/go-micro-chassis/logger"
)

func main() {
	if os.Getenv("ORDERS_DB_DSN") == "" { // the platform sets it in production
		_ = os.Setenv("ORDERS_DB_DSN", "postgres://app:app@127.0.0.1:5432/orders?sslmode=disable")
	}
	config.MustInit(config.WithFile("database/sqldb/examples/config.yaml"))
	log := logger.Default()

	db, err := sqldb.InstallClientManager()
	if err != nil {
		log.Error(context.Background(), "install", "err", err)
		return
	}
	a := app.New(app.WithName("orders"), app.WithBanner(false))
	_ = a.Register(db) // infrastructure first, transports after it

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()

	select {
	case <-a.Running():
		query(context.Background())
		cancel() // as SIGTERM
	case <-a.Done():
	}
	log.Info(context.Background(), "run returned", "err", <-done)
}

// query is what a repository does: get the client by name, then use it.
func query(ctx context.Context) {
	db, err := sqldb.GetClient("master")
	if err != nil {
		logger.Default().Error(ctx, "get client", "err", err)
		return
	}
	var version string
	err = db.QueryRowContext(ctx, "SELECT version()").Scan(&version)
	logger.Default().Info(ctx, "query", "version", version, "err", err)
}
