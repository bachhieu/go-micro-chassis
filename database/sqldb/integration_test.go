//go:build integration

package sqldb

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/app/health"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/config"
)

// Integration tests run against real servers: make dev-up, then
// make test-integration. A driver whose DSN variable is empty is skipped.

type integrationDriver struct {
	driver string
	env    string
	// placeholder returns the bind parameter n (1-based) of the driver.
	placeholder func(n int) string
	// withPassword returns dsn with its password replaced.
	withPassword func(t *testing.T, dsn, password string) string
}

var integrationDrivers = []integrationDriver{
	{
		driver:      DriverPostgres,
		env:         "CHASSIS_TEST_POSTGRES_DSN",
		placeholder: func(n int) string { return fmt.Sprintf("$%d", n) },
		withPassword: func(t *testing.T, dsn, password string) string {
			t.Helper()
			u, err := url.Parse(dsn)
			if err != nil {
				t.Fatalf("parse postgres DSN: %v", err)
			}
			u.User = url.UserPassword(u.User.Username(), password)
			return u.String()
		},
	},
	{
		driver:      DriverMySQL,
		env:         "CHASSIS_TEST_MYSQL_DSN",
		placeholder: func(int) string { return "?" },
		withPassword: func(t *testing.T, dsn, password string) string {
			t.Helper()
			c, err := mysql.ParseDSN(dsn)
			if err != nil {
				t.Fatalf("parse mysql DSN: %v", err)
			}
			c.Passwd = password
			return c.FormatDSN()
		},
	},
}

func integrationDSN(t *testing.T, d integrationDriver) string {
	t.Helper()
	dsn := os.Getenv(d.env)
	if dsn == "" {
		t.Skipf("%s not set; run make dev-up and make test-integration", d.env)
	}
	return dsn
}

func integrationConfig(driver, dsn string) Config {
	c := DefaultClientConfig()
	c.Driver, c.DSN, c.ConnectTimeout = driver, config.Secret(dsn), 10*time.Second
	return Config{Clients: map[string]ClientConfig{"main": c}}
}

func uniqueName(t *testing.T) string {
	t.Helper()
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return "chassis_it_" + hex.EncodeToString(b)
}

func TestIntegrationQueryThroughApp(t *testing.T) {
	for _, d := range integrationDrivers {
		t.Run(d.driver, func(t *testing.T) {
			dsn := integrationDSN(t, d)
			m := NewManager(WithSection("sql-"+d.driver), WithConfig(integrationConfig(d.driver, dsn)))
			a := app.New(app.WithName("orders"), app.WithBanner(false))
			if err := a.Register(m); err != nil {
				t.Fatal(err)
			}
			stop := chassistest.Start(t, a)

			db, err := m.Client("main")
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			table := uniqueName(t)
			if _, err := db.ExecContext(ctx, "CREATE TABLE "+table+" (id INT PRIMARY KEY, name VARCHAR(50) NOT NULL)"); err != nil {
				t.Fatalf("create table: %v", err)
			}
			t.Cleanup(func() {
				// The app is stopped by then: drop with a client of its own.
				cleanup := NewManager(WithConfig(integrationConfig(d.driver, dsn)))
				if err := cleanup.Init(context.Background()); err != nil {
					t.Errorf("cleanup init: %v", err)
					return
				}
				defer func() { _ = cleanup.Stop(context.Background()) }()
				c, _ := cleanup.Client("main")
				if _, err := c.ExecContext(context.Background(), "DROP TABLE "+table); err != nil {
					t.Errorf("drop table: %v", err)
				}
			})

			insert := fmt.Sprintf("INSERT INTO %s (id, name) VALUES (%s, %s)", table, d.placeholder(1), d.placeholder(2))
			if _, err := db.ExecContext(ctx, insert, 1, "first order"); err != nil {
				t.Fatalf("insert: %v", err)
			}
			var name string
			query := fmt.Sprintf("SELECT name FROM %s WHERE id = %s", table, d.placeholder(1))
			if err := db.QueryRowContext(ctx, query, 1).Scan(&name); err != nil || name != "first order" {
				t.Fatalf("select = %q, %v; want first order", name, err)
			}

			if r := a.Health(ctx); r.Status != health.StatusHealthy {
				t.Errorf("health = %s, want healthy", r.Status)
			}
			if err := stop(); err != nil {
				t.Fatal(err)
			}
			if _, err := m.Client("main"); !errors.Is(err, ErrClientNotReady) {
				t.Errorf("Client after shutdown = %v, want ErrClientNotReady", err)
			}
		})
	}
}

func TestIntegrationWrongPasswordFailsInitWithoutLeakingIt(t *testing.T) {
	for _, d := range integrationDrivers {
		t.Run(d.driver, func(t *testing.T) {
			const password = "wrong-hunter2"
			dsn := d.withPassword(t, integrationDSN(t, d), password)
			m := NewManager(WithConfig(integrationConfig(d.driver, dsn)))
			err := m.Init(context.Background())
			if err == nil {
				_ = m.Stop(context.Background())
				t.Fatal("Init succeeded with a wrong password")
			}
			if strings.Contains(err.Error(), password) {
				t.Fatalf("error leaks the password: %v", err)
			}
		})
	}
}

// TestIntegrationReconnectsAfterConnectionsAreKilled covers a database that
// drops every connection while the service runs (restart, failover):
// database/sql discards the dead connections and Check opens new ones.
func TestIntegrationReconnectsAfterConnectionsAreKilled(t *testing.T) {
	d := integrationDrivers[0] // pg_terminate_backend is PostgreSQL only
	dsn := integrationDSN(t, d)
	m := NewManager(WithConfig(integrationConfig(d.driver, dsn)))
	ctx := context.Background()
	if err := m.Init(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Stop(context.Background()) })
	db, _ := m.Client("main")
	// Hold 3 connections at once so the pool keeps 3 idle ones to kill.
	var conns []*sql.Conn
	for range 3 {
		c, err := db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
	}
	for _, c := range conns {
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if idle := db.Stats().Idle; idle < 3 {
		t.Fatalf("idle connections = %d, want 3", idle)
	}

	killer := NewManager(WithConfig(integrationConfig(d.driver, dsn)))
	if err := killer.Init(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = killer.Stop(context.Background()) })
	k, _ := killer.Client("main")
	var killed int
	if err := k.QueryRowContext(ctx, `SELECT count(pg_terminate_backend(pid)) FROM pg_stat_activity
		WHERE datname = current_database() AND pid <> pg_backend_pid() AND application_name = ''`).Scan(&killed); err != nil {
		t.Fatalf("terminate backends: %v", err)
	}
	if killed == 0 {
		t.Fatal("no connection was terminated")
	}

	if err := m.Check(ctx); err != nil {
		t.Fatalf("Check after the connections were killed = %v, want a reconnect", err)
	}
	var one int
	if err := db.QueryRowContext(ctx, "SELECT 1").Scan(&one); err != nil {
		t.Fatalf("query after reconnect: %v", err)
	}
}
