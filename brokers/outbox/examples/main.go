// Command examples adds a message in a transaction that commits and one in a
// transaction that does not, and shows that only the first is sent.
//
//	make dev-up
//	go run ./brokers/outbox/examples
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
	"time"

	"github.com/bachhieu/go-micro-chassis/brokers"
	"github.com/bachhieu/go-micro-chassis/brokers/outbox"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/database/sqldb"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// printer plays the broker. A service uses a client of brokers/kafka or another
// adapter.
type printer struct{ sent chan struct{} }

func (p printer) Publish(ctx context.Context, msg *brokers.Message) error {
	logger.Info(ctx, "message sent", "topic", msg.Topic, "key", msg.Key, "payload", string(msg.Payload))
	p.sent <- struct{}{}
	return nil
}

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
	schema, err := os.ReadFile("brokers/outbox/schema/postgres.sql")
	if err != nil {
		return fmt.Errorf("read the table: %w", err)
	}
	if _, err := db.ExecContext(ctx, "DROP SCHEMA IF EXISTS outbox_example CASCADE; CREATE SCHEMA outbox_example; SET search_path TO outbox_example; "+string(schema)+" SET search_path TO DEFAULT"); err != nil {
		return fmt.Errorf("create the table: %w", err)
	}
	defer func() { _, _ = db.ExecContext(ctx, "DROP SCHEMA outbox_example CASCADE") }()

	cfg := outbox.DefaultConfig()
	cfg.SQLClient, cfg.Table, cfg.PollInterval = "master", "outbox_example.outbox", 100*time.Millisecond
	broker := printer{sent: make(chan struct{}, 10)}
	box := outbox.New("orders", broker, outbox.WithConfig(cfg))
	if err := box.Init(ctx); err != nil { // the app does this, and what follows
		return err
	}
	stopped := make(chan error, 1)
	go func() { stopped <- box.Start(ctx, func() {}) }()

	if err := createOrder(ctx, db, box, "1", nil); err != nil {
		return err
	}
	err = createOrder(ctx, db, box, "2", errors.New("out of stock"))
	logger.Info(ctx, "order 2 was not created, so it has no message", "err", err)

	select {
	case <-broker.sent:
	case <-time.After(5 * time.Second):
		return errors.New("no message was sent")
	}
	return errors.Join(box.Stop(ctx), <-stopped)
}

// createOrder stores an order and its message, or neither when failure is set.
func createOrder(ctx context.Context, db *sql.DB, box *outbox.Outbox, id string, failure error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("create order: %w", err)
	}
	defer func() { _ = tx.Rollback() }() // does nothing after Commit
	// ... insert the order with tx ...
	if err := box.Add(ctx, tx, &brokers.Message{Topic: "orders.created", Key: id, Payload: []byte(`{"id":"` + id + `"}`)}); err != nil {
		return fmt.Errorf("create order: %w", err)
	}
	if failure != nil {
		return failure
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("create order: %w", err)
	}
	return nil
}
