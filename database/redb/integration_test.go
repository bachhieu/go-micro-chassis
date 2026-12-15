//go:build integration

package redb

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/app/health"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/config"
)

// Integration tests run against a real server: make dev-up, then
// make test-integration. They are skipped when CHASSIS_TEST_REDIS_ADDR is
// empty; CHASSIS_TEST_REDIS_PASSWORD is the server's password.

func integrationConfig(t *testing.T) Config {
	t.Helper()
	addr := os.Getenv("CHASSIS_TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("CHASSIS_TEST_REDIS_ADDR not set; run make dev-up and make test-integration")
	}
	c := DefaultClientConfig()
	c.Addrs, c.ConnectTimeout = []string{addr}, 10*time.Second
	c.Password = config.Secret(os.Getenv("CHASSIS_TEST_REDIS_PASSWORD"))
	return Config{Clients: map[string]ClientConfig{"cache": c}}
}

func uniqueKey(t *testing.T) string {
	t.Helper()
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return "chassis:it:" + hex.EncodeToString(b)
}

func TestIntegrationSetGetThroughApp(t *testing.T) {
	m := NewManager(WithConfig(integrationConfig(t)))
	a := app.New(app.WithName("orders"), app.WithBanner(false))
	if err := a.RegisterOptional(m); err != nil {
		t.Fatal(err)
	}
	stop := chassistest.Start(t, a)

	c, err := m.Client("cache")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	key := uniqueKey(t)
	if err := c.Set(ctx, key, "hello", time.Minute).Err(); err != nil {
		t.Fatalf("set: %v", err)
	}
	if got, err := c.Get(ctx, key).Result(); err != nil || got != "hello" {
		t.Fatalf("get = %q, %v; want hello", got, err)
	}
	if err := c.Del(ctx, key).Err(); err != nil {
		t.Fatalf("del: %v", err)
	}
	if r := a.Health(ctx); r.Status != health.StatusHealthy {
		t.Errorf("health = %s, want healthy", r.Status)
	}

	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Client("cache"); !errors.Is(err, ErrClientNotReady) {
		t.Errorf("Client after shutdown = %v, want ErrClientNotReady", err)
	}
}

func TestIntegrationWrongPasswordFailsInitWithoutLeakingIt(t *testing.T) {
	const password = "wrong-hunter2"
	cfg := integrationConfig(t)
	c := cfg.Clients["cache"]
	c.Password = password
	cfg.Clients["cache"] = c

	m := NewManager(WithConfig(cfg))
	err := m.Init(context.Background())
	if err == nil {
		_ = m.Stop(context.Background())
		t.Fatal("Init succeeded with a wrong password")
	}
	if strings.Contains(err.Error(), password) {
		t.Fatalf("error leaks the password: %v", err)
	}
}

// TestIntegrationReconnectsAfterConnectionsAreKilled covers a server that
// drops every connection while the service runs (restart, failover).
func TestIntegrationReconnectsAfterConnectionsAreKilled(t *testing.T) {
	cfg := integrationConfig(t)
	m := NewManager(WithConfig(cfg))
	ctx := context.Background()
	if err := m.Init(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Stop(context.Background()) })
	c, _ := m.Client("cache")
	if err := c.Ping(ctx).Err(); err != nil {
		t.Fatal(err)
	}

	killer := NewManager(WithConfig(cfg))
	if err := killer.Init(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = killer.Stop(context.Background()) })
	k, _ := killer.Client("cache")
	killed, err := k.Do(ctx, "CLIENT", "KILL", "TYPE", "normal", "SKIPME", "yes").Int()
	if err != nil {
		t.Fatalf("client kill: %v", err)
	}
	if killed == 0 {
		t.Fatal("no connection was killed")
	}

	if err := m.Check(ctx); err != nil {
		t.Fatalf("Check after the connections were killed = %v, want a reconnect", err)
	}
}
