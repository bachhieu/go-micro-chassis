// Command examples delivers the same message three times and shows that the
// handler runs once.
//
//	make dev-up
//	go run ./brokers/inbox/examples
//
// The database is ORDERS_DB_DSN, by default the PostgreSQL of make dev-up;
// without it, the error is logged.
package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"

	"github.com/bachhieu/go-micro-chassis/brokers"
	"github.com/bachhieu/go-micro-chassis/brokers/inbox"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/database/sqldb"
	"github.com/bachhieu/go-micro-chassis/logger"
)

func main() {
	ctx := context.Background()
	if err := run(ctx); err != nil {
		logger.Error(ctx, "example failed, is make dev-up running?", "err", err)
	}
}

func run(ctx context.Context) error {
	dsn := os.Getenv("ORDERS_DB_DSN")
	if dsn == "" {
		dsn = "postgres://chassis:chassis@127.0.0.1:15432/chassis?sslmode=disable" //nolint:gosec // the container of make dev-up
	}
	client := sqldb.DefaultClientConfig()
	client.Driver, client.DSN = sqldb.DriverPostgres, config.Secret(dsn)
	databases, err := sqldb.InstallClientManager(sqldb.WithConfig(sqldb.Config{Clients: map[string]sqldb.ClientConfig{"master": client}}))
	if err != nil {
		return err
	}
	if err := databases.Init(ctx); err != nil {
		return err
	}
	defer func() { _ = databases.Stop(ctx) }()
	db, err := sqldb.GetClient("master")
	if err != nil {
		return err
	}

	// A service has the table in a migration.
	schema, err := os.ReadFile("brokers/inbox/schema/postgres.sql")
	if err != nil {
		return fmt.Errorf("read the table: %w", err)
	}
	if _, err := db.ExecContext(ctx, "DROP SCHEMA IF EXISTS inbox_example CASCADE; CREATE SCHEMA inbox_example; SET search_path TO inbox_example; "+
		string(schema)+" CREATE TABLE stock (sku TEXT PRIMARY KEY, reserved INT NOT NULL); INSERT INTO stock VALUES ('A', 0); SET search_path TO DEFAULT"); err != nil {
		return fmt.Errorf("create the tables: %w", err)
	}
	defer func() { _, _ = db.ExecContext(ctx, "DROP SCHEMA inbox_example CASCADE") }()

	cfg := inbox.DefaultConfig()
	cfg.SQLClient, cfg.Table = "master", "inbox_example.inbox"
	box := inbox.New("stock", inbox.WithConfig(cfg))
	if err := box.Init(ctx); err != nil { // the app does this
		return err
	}
	// A consumer of brokers/nats or another adapter calls the handler.
	handle := box.Handler(reserve)
	msg := &brokers.Message{ID: brokers.NewID(), Topic: "orders.created", Payload: []byte(`{"sku":"A"}`)}
	for range 3 { // the broker delivers it again, after a crash for example
		if err := handle(ctx, msg); err != nil {
			return err
		}
	}
	var reserved int
	if err := db.QueryRowContext(ctx, "SELECT reserved FROM inbox_example.stock WHERE sku = 'A'").Scan(&reserved); err != nil {
		return fmt.Errorf("read the stock: %w", err)
	}
	logger.Info(ctx, "a message delivered three times was handled once", "reserved", reserved)
	if reserved != 1 {
		return errors.New("the message was handled more than once")
	}
	return nil
}

// reserve changes the stock in the transaction of the inbox.
func reserve(ctx context.Context, tx *sql.Tx, _ *brokers.Message) error {
	if _, err := tx.ExecContext(ctx, "UPDATE inbox_example.stock SET reserved = reserved + 1 WHERE sku = 'A'"); err != nil {
		return fmt.Errorf("reserve: %w", err)
	}
	return nil
}
