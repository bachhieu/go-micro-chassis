//go:build integration

package inbox

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/brokers"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/database/sqldb"
	"github.com/bachhieu/go-micro-chassis/resilience/retry"
)

// Integration tests run against real servers: make dev-up, then
// make test-integration. A database whose DSN variable is empty is skipped. They
// replace the default manager of sqldb: none is parallel.

// database is a table of its own in a real database.
type database struct {
	driver string
	db     *sql.DB
	table  string
}

// eachDatabase runs test on PostgreSQL and on MySQL.
func eachDatabase(t *testing.T, test func(t *testing.T, d *database)) {
	t.Helper()
	for driver, env := range map[string]string{
		sqldb.DriverPostgres: "CHASSIS_TEST_POSTGRES_DSN",
		sqldb.DriverMySQL:    "CHASSIS_TEST_MYSQL_DSN",
	} {
		t.Run(driver, func(t *testing.T) {
			dsn := os.Getenv(env)
			if dsn == "" {
				t.Skipf("%s not set; run make dev-up and make test-integration", env)
			}
			test(t, openDatabase(t, driver, dsn))
		})
	}
}

func openDatabase(t *testing.T, driver, dsn string) *database {
	t.Helper()
	ctx := context.Background()
	client := sqldb.DefaultClientConfig()
	client.Driver, client.DSN = driver, config.Secret(dsn)
	m := sqldb.NewManager(sqldb.WithConfig(sqldb.Config{Clients: map[string]sqldb.ClientConfig{"master": client}}))
	if err := m.Init(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Stop(ctx) })
	t.Cleanup(sqldb.ReplaceDefault(m))
	db, err := m.Client("master")
	if err != nil {
		t.Fatal(err)
	}
	d := &database{driver: driver, db: db, table: "inbox_it_" + brokers.NewID()[:8]}
	schema, err := os.ReadFile("schema/" + driver + ".sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range strings.Split(strings.NewReplacer("inbox_handled_at", d.table+"_handled_at",
		"TABLE inbox", "TABLE "+d.table, "ON inbox", "ON "+d.table).Replace(string(schema)), ";") {
		if strings.TrimSpace(stripComments(stmt)) != "" {
			d.exec(t, stmt)
		}
	}
	t.Cleanup(func() { d.exec(t, "DROP TABLE "+d.table) })
	return d
}

func stripComments(s string) string {
	var lines []string
	for _, l := range strings.Split(s, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(l), "--") {
			lines = append(lines, l)
		}
	}
	return strings.Join(lines, "\n")
}

func (d *database) exec(t *testing.T, query string) {
	t.Helper()
	if _, err := d.db.ExecContext(context.Background(), query); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

func (d *database) count(t *testing.T, where string) int {
	t.Helper()
	var n int
	if err := d.db.QueryRowContext(context.Background(), "SELECT count(*) FROM "+d.table+" WHERE "+where).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (d *database) config() Config {
	cfg := validConfig()
	cfg.Table = d.table
	return cfg
}

// open returns an inbox on the table, after Init.
func (d *database) open(t *testing.T, name string, cfg Config) *Inbox {
	t.Helper()
	i := New(name, WithConfig(cfg))
	if err := i.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	return i
}

// start runs the purging of i until the test ends.
func start(t *testing.T, i *Inbox) {
	t.Helper()
	ctx := context.Background()
	ready, result := make(chan struct{}), make(chan error, 1)
	go func() { result <- i.Start(ctx, func() { close(ready) }) }()
	<-ready
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if err := errors.Join(i.Stop(ctx), <-result); err != nil {
			t.Errorf("stop: %v", err)
		}
	})
}

// claim claims msg in a transaction that commits when commit is set.
func (d *database) claim(t *testing.T, i *Inbox, msg *brokers.Message, commit bool) bool {
	t.Helper()
	ctx := context.Background()
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	first, err := i.Claim(ctx, tx, msg)
	if err != nil {
		t.Fatal(err)
	}
	if commit {
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	return first
}

func TestIntegrationClaimsOnce(t *testing.T) {
	eachDatabase(t, func(t *testing.T, d *database) {
		i := d.open(t, "orders", d.config())
		msg := &brokers.Message{ID: "m-1", Topic: "orders.created"}
		if !d.claim(t, i, msg, false) {
			t.Fatal("first claim: false")
		}
		if !d.claim(t, i, msg, true) {
			t.Fatal("claim after a rollback: false, want true: a rolled back claim does not count")
		}
		if d.claim(t, i, msg, true) {
			t.Error("second claim: true, want false")
		}
		other := New("billing", WithConfig(d.config()))
		if err := other.Init(context.Background()); err != nil {
			t.Fatal(err)
		}
		if !d.claim(t, other, msg, true) {
			t.Error("another inbox on the same table: false, want true")
		}
		if n := d.count(t, "message_id = 'm-1'"); n != 2 {
			t.Errorf("%d rows, want one per inbox", n)
		}
	})
}

func TestIntegrationHandlerCallsOnce(t *testing.T) {
	eachDatabase(t, func(t *testing.T, d *database) {
		i := d.open(t, "orders", d.config())
		var calls atomic.Int32
		fail := errors.New("stock service down")
		failing := true
		h := i.Handler(func(ctx context.Context, tx *sql.Tx, msg *brokers.Message) error {
			calls.Add(1)
			if _, err := tx.ExecContext(ctx, "SELECT 1"); err != nil {
				return err
			}
			if failing {
				return fail
			}
			return nil
		})
		ctx := context.Background()
		msg := &brokers.Message{ID: "m-2", Topic: "orders.created"}
		if err := h(ctx, msg); !errors.Is(err, fail) {
			t.Fatalf("Handler = %v, want the error of fn", err)
		}
		if d.count(t, "1 = 1") != 0 {
			t.Fatal("a failed message is remembered")
		}
		failing = false
		for range 3 {
			if err := h(ctx, msg); err != nil {
				t.Fatal(err)
			}
		}
		if got := calls.Load(); got != 2 {
			t.Errorf("fn called %d times, want 2: once failing, once handled", got)
		}
		if err := h(ctx, &brokers.Message{Topic: "orders.created"}); !errors.Is(err, ErrNoID) || !retry.IsPermanent(err) {
			t.Errorf("message without an ID = %v, want a permanent ErrNoID", err)
		}
	})
}

func TestIntegrationReplicasHandleOnce(t *testing.T) {
	eachDatabase(t, func(t *testing.T, d *database) {
		i := d.open(t, "orders", d.config())
		var calls atomic.Int32
		h := i.Handler(func(context.Context, *sql.Tx, *brokers.Message) error {
			calls.Add(1)
			time.Sleep(50 * time.Millisecond) // the others wait for this transaction
			return nil
		})
		var wg sync.WaitGroup
		errs := make(chan error, 8)
		for range 8 {
			wg.Go(func() { errs <- h(context.Background(), &brokers.Message{ID: "m-3"}) })
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Error(err)
			}
		}
		if got := calls.Load(); got != 1 {
			t.Errorf("fn called %d times, want 1", got)
		}
	})
}

func TestIntegrationForgetsOldMessages(t *testing.T) {
	m := chassistest.NewMetrics(t)
	prev := otel.GetMeterProvider()
	otel.SetMeterProvider(m.Provider)
	t.Cleanup(func() { otel.SetMeterProvider(prev) })
	eachDatabase(t, func(t *testing.T, d *database) {
		cfg := d.config()
		cfg.Keep = time.Hour
		i := d.open(t, "orders", cfg)
		other := d.open(t, "billing", cfg)
		for _, id := range []string{"old", "new"} {
			d.claim(t, i, &brokers.Message{ID: id}, true)
			d.claim(t, other, &brokers.Message{ID: id}, true)
		}
		older := "handled_at - INTERVAL '2 hours'"
		if d.driver == sqldb.DriverMySQL {
			older = "handled_at - INTERVAL 2 HOUR"
		}
		d.exec(t, "UPDATE "+d.table+" SET handled_at = "+older+" WHERE message_id = 'old'")
		start(t, i) // forgets at once
		deadline := time.Now().Add(5 * time.Second)
		for d.count(t, "consumer = 'orders' AND message_id = 'old'") != 0 {
			if time.Now().After(deadline) {
				t.Fatal("the old message is still remembered")
			}
			time.Sleep(10 * time.Millisecond)
		}
		if d.count(t, "consumer = 'orders' AND message_id = 'new'") != 1 {
			t.Error("a message younger than keep was forgotten")
		}
		if d.count(t, "consumer = 'billing'") != 2 {
			t.Error("the rows of another inbox were deleted")
		}
		if !d.claim(t, i, &brokers.Message{ID: "old"}, true) {
			t.Error("a forgotten message: false, want true")
		}
		if v, _ := m.Value(t, "chassis.inbox.forgotten", attribute.String("inbox", "orders")); v < 1 {
			t.Errorf("chassis.inbox.forgotten = %v, want at least 1", v)
		}
	})
}

func TestIntegrationMissingTable(t *testing.T) {
	eachDatabase(t, func(t *testing.T, d *database) {
		cfg := d.config()
		cfg.Table += "_missing"
		if err := New("it", WithConfig(cfg)).Init(context.Background()); err == nil || !strings.Contains(err.Error(), "is the migration missing?") {
			t.Errorf("Init = %v, want a hint about the migration", err)
		}
	})
}

func TestIntegrationModuleContract(t *testing.T) {
	eachDatabase(t, func(t *testing.T, d *database) {
		chassistest.RunModuleContract(t, func(testing.TB) app.Module { return New("it", WithConfig(d.config())) })
	})
}
