package inbox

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

func validConfig() Config {
	cfg := DefaultConfig()
	cfg.SQLClient = "master"
	return cfg
}

func TestValidate(t *testing.T) {
	t.Parallel()
	if err := validConfig().Validate(); err != nil {
		t.Fatalf("valid config: %v", err)
	}
	for name, change := range map[string]func(*Config){
		"sql_client":     func(c *Config) { c.SQLClient = "" },
		"table":          func(c *Config) { c.Table = "inbox; DROP TABLE x" },
		"keep":           func(c *Config) { c.Keep = 0 },
		"purge_interval": func(c *Config) { c.PurgeInterval = -time.Second },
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
		q := newQueries(version, "shop.inbox")
		for _, s := range []string{q.probe, q.insert, q.purge} {
			if strings.ContainsAny(s, "{}") || (placeholder == "?" && strings.Contains(s, "$")) {
				t.Errorf("%s: %q has a placeholder left", version, s)
			}
			if !strings.Contains(s, "shop.inbox") {
				t.Errorf("%s: %q is not about the table", version, s)
			}
		}
		if !strings.Contains(q.insert, "VALUES ("+placeholder) {
			t.Errorf("%s: insert = %q", version, q.insert)
		}
	}
}

// TestNotReady uses the default manager of sqldb: not parallel.
func TestNotReady(t *testing.T) {
	ctx := context.Background()
	i := New("orders", WithConfig(validConfig()))
	if _, err := i.Claim(ctx, nil, &brokers.Message{ID: "1"}); !errors.Is(err, ErrNotReady) {
		t.Errorf("Claim before Init = %v, want ErrNotReady", err)
	}
	if err := i.Handler(nil)(ctx, &brokers.Message{ID: "1"}); !errors.Is(err, ErrNotReady) {
		t.Errorf("Handler before Init = %v, want ErrNotReady", err)
	}
	if err := i.Init(ctx); !errors.Is(err, sqldb.ErrManagerNotInstalled) {
		t.Errorf("Init = %v, want ErrManagerNotInstalled", err)
	}
	if err := i.Stop(ctx); err != nil {
		t.Errorf("Stop before Start = %v", err)
	}
}
