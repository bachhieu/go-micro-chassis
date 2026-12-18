package outbox

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/bachhieu/go-micro-chassis/brokers"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/database/sqldb"
)

func TestMain(m *testing.M) { chassistest.VerifyTestMain(m) }

type noPublisher struct{}

func (noPublisher) Publish(context.Context, *brokers.Message) error { return nil }

func validConfig() Config {
	cfg := DefaultConfig()
	cfg.SQLClient = "master"
	return cfg
}

func TestValidate(t *testing.T) {
	t.Parallel()
	if err := validConfig().Validate(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Config){
		"no client":       func(c *Config) { c.SQLClient = "" },
		"no table":        func(c *Config) { c.Table = "" },
		"injection":       func(c *Config) { c.Table = "outbox; DROP TABLE orders" },
		"quote":           func(c *Config) { c.Table = "out'box" },
		"poll interval":   func(c *Config) { c.PollInterval = 0 },
		"publish timeout": func(c *Config) { c.PublishTimeout = 0 },
		"give up":         func(c *Config) { c.GiveUpAfter = 0 },
		"batch":           func(c *Config) { c.BatchSize = 0 },
		"keep":            func(c *Config) { c.Keep = -time.Second },
	} {
		cfg := validConfig()
		change(&cfg)
		if cfg.Validate() == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestQueriesOfEachDatabase(t *testing.T) {
	t.Parallel()
	for version, placeholder := range map[string]string{"PostgreSQL 18.1 on x86_64": "$1", "8.4.3": "?", "11.4.2-MariaDB": "?"} {
		q := newQueries(version, "shop.outbox", false)
		kept := newQueries(version, "shop.outbox", true)
		for _, s := range []string{q.probe, q.insert, q.lock, q.unlock, q.pick, q.remove, q.postpone, q.giveUp, q.stats,
			kept.probe, kept.pick, kept.remove, kept.stats, kept.purge} {
			if strings.ContainsAny(s, "{}") || (placeholder == "?" && strings.Contains(s, "$")) {
				t.Errorf("%s: %q has a placeholder left", version, s)
			}
		}
		if !strings.Contains(q.remove, "DELETE FROM shop.outbox WHERE id = "+placeholder) {
			t.Errorf("%s: remove = %q", version, q.remove)
		}
		if q.purge != "" || strings.Contains(q.pick+q.probe+q.stats, "sent_at") {
			t.Errorf("%s: sent_at without keep", version)
		}
		if !strings.Contains(kept.remove, "SET sent_at = ") || !strings.Contains(kept.purge, "sent_at < ") ||
			strings.Count(kept.pick, "sent_at IS NULL") != 2 || !strings.Contains(kept.probe, "sent_at IS NULL") {
			t.Errorf("%s: keep: remove = %q, purge = %q, pick = %q", version, kept.remove, kept.purge, kept.pick)
		}
	}
}

func TestWait(t *testing.T) {
	t.Parallel()
	for attempts, want := range map[int]time.Duration{0: time.Second, 1: 2 * time.Second, 5: 32 * time.Second, 6: time.Minute, 1000: time.Minute} {
		if got := wait(attempts); got != want {
			t.Errorf("wait(%d) = %v, want %v", attempts, got, want)
		}
	}
}

func TestCut(t *testing.T) {
	t.Parallel()
	if got := cut("a\x00b\xff" + strings.Repeat("é", 600)); got != "ab"+strings.Repeat("é", maxError-2) {
		t.Errorf("cut = %q", got)
	}
}

// TestNotReady uses the default manager of sqldb: not parallel.
func TestNotReady(t *testing.T) {
	ctx := context.Background()
	o := New("orders", noPublisher{}, WithConfig(validConfig()))
	if err := o.Add(ctx, nil, &brokers.Message{Topic: "orders"}); !errors.Is(err, ErrNotReady) {
		t.Errorf("Add before Init = %v, want ErrNotReady", err)
	}
	if err := o.Init(ctx); !errors.Is(err, sqldb.ErrManagerNotInstalled) {
		t.Errorf("Init = %v, want ErrManagerNotInstalled", err)
	}
	if err := New("orders", nil, WithConfig(validConfig())).Init(ctx); err == nil {
		t.Error("a nil publisher was accepted")
	}
	if err := o.Stop(ctx); err != nil {
		t.Errorf("Stop after a failed Init = %v", err)
	}
}
