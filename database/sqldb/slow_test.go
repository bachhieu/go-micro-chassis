package sqldb

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/bachhieu/go-micro-chassis/logger"
)

// TestSlowQueryIsLogged replaces the logger of the process: not parallel. No
// OpenTelemetry SDK is installed.
func TestSlowQueryIsLogged(t *testing.T) {
	prev := slog.Default()
	t.Cleanup(func() { logger.SetDefault(prev) })

	tests := []struct {
		name      string
		threshold time.Duration
		opts      []Option
		want      string // "" for no record
	}{
		{name: "slow", threshold: time.Millisecond, want: `query="` + updateSQL + `"`},
		{name: "without text", threshold: time.Millisecond, opts: []Option{WithoutQueryText()}, want: "operation=sql.conn.exec"},
		{name: "fast", threshold: time.Hour},
		{name: "off", threshold: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			logger.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
			cfg := clients("master")
			c := cfg.Clients["master"]
			c.SlowThreshold = tt.threshold
			cfg.Clients["master"] = c
			m, d := newTestManager(t, append(tt.opts, WithConfig(cfg))...)
			if err := m.Init(context.Background()); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = m.Stop(context.Background()) }()
			db, err := m.Client("master")
			if err != nil {
				t.Fatal(err)
			}

			d.delay.Store(int64(5 * time.Millisecond))
			if _, err := db.ExecContext(logger.WithAttrs(context.Background(), "request_id", "r-1"), updateSQL, "s3cret-value", 42); err != nil {
				t.Fatal(err)
			}

			out := logs.String()
			if got := strings.Contains(out, `module=sql client=master operation=sql.conn.exec`); got != (tt.want != "") || !strings.Contains(out, tt.want) {
				t.Errorf("want %q:\n%s", tt.want, out)
			}
			if strings.Contains(out, "s3cret") || (tt.opts != nil && strings.Contains(out, updateSQL)) {
				t.Errorf("the record has the arguments or the text:\n%s", out)
			}
		})
	}
}
