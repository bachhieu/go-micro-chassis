// Command examples is a service with SQL migrations. The same binary runs
// the migrations as a deploy step and serves:
//
//	go run ./database/sqldb/examples migrate status
//	go run ./database/sqldb/examples migrate up
//	go run ./database/sqldb/examples
//
// Serving checks that the schema is at version 2 or later and fails at
// startup otherwise. The database is ORDERS_DB_DSN, by default the
// PostgreSQL of make dev-up; without it, startup fails and the error is
// logged.
package main

import (
	"context"
	"embed"
	"errors"
	"os"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/database/sqldb"
	"github.com/bachhieu/go-micro-chassis/logger"
)

//go:embed migrations/*.sql
var migrations embed.FS

// schemaVersion is the latest migration this code needs.
const schemaVersion = 2

func main() {
	if os.Getenv("ORDERS_DB_DSN") == "" { // the platform sets it in production
		_ = os.Setenv("ORDERS_DB_DSN", "postgres://chassis:chassis@127.0.0.1:15432/chassis?sslmode=disable")
	}
	config.MustInit(config.WithFile("database/sqldb/examples/config.yaml"))

	if len(os.Args) > 1 && os.Args[1] == "migrate" {
		if err := migrate(context.Background(), os.Args[2:]); err != nil {
			logger.Default().Error(context.Background(), "migrate", "err", err)
			os.Exit(1)
		}
		return
	}
	serve()
}

// migrate runs "migrate up" or "migrate status", as a Kubernetes Job or a
// deploy step would, without starting the app.
func migrate(ctx context.Context, args []string) error {
	m := sqldb.NewManager() // no WithMinSchemaVersion: the schema may be old
	if err := m.Init(ctx); err != nil {
		return err
	}
	defer func() { _ = m.Stop(ctx) }()
	g, err := m.Migrator("master", migrations)
	if err != nil {
		return err
	}

	log := logger.Default()
	switch cmd := append(args, "status")[0]; cmd {
	case "up":
		done, err := g.Up(ctx)
		log.Info(ctx, "migrate up", "applied", len(done))
		return err
	case "status":
		status, err := g.Status(ctx)
		for _, s := range status {
			log.Info(ctx, "migration", "version", s.Version, "name", s.Name, "applied", s.Applied)
		}
		return err
	default:
		return errors.New("usage: migrate up|status")
	}
}

func serve() {
	log := logger.Default()
	db, err := sqldb.InstallClientManager(sqldb.WithMinSchemaVersion("master", schemaVersion))
	if err != nil {
		log.Error(context.Background(), "install", "err", err)
		return
	}
	a := app.New(app.WithName("orders"), app.WithBanner(false))
	_ = a.Register(db) // infrastructure first, transports after it

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()

	select {
	case <-a.Running():
		count(context.Background())
		cancel() // as SIGTERM
	case <-a.Done():
	}
	log.Info(context.Background(), "run returned", "err", <-done)
}

// count is what a repository does: get the client by name, then use it.
func count(ctx context.Context) {
	db, err := sqldb.GetClient("master")
	if err != nil {
		logger.Default().Error(ctx, "get client", "err", err)
		return
	}
	var n int
	err = db.QueryRowContext(ctx, "SELECT count(*) FROM orders").Scan(&n)
	logger.Default().Info(ctx, "orders", "count", n, "err", err)
}
