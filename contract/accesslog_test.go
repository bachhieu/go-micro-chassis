package contract_test

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/bachhieu/go-micro-chassis/contract"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// TestAccessLog replaces the logger of the process: not parallel.
func TestAccessLog(t *testing.T) {
	prev := slog.Default()
	t.Cleanup(func() { logger.SetDefault(prev) })

	tests := []struct {
		name     string
		log      contract.AccessLog
		failed   bool
		duration time.Duration
		want     string // "" for no record
	}{
		{name: "normal", log: contract.AccessLog{Enabled: true, SlowThreshold: time.Second}, duration: 999 * time.Millisecond, want: "level=INFO msg=req path=/a duration=999ms request_id=\"\""},
		{name: "failed", log: contract.AccessLog{Enabled: true, SlowThreshold: time.Second}, failed: true, want: "level=ERROR msg=req path=/a duration=0s request_id=\"\""},
		{name: "slow", log: contract.AccessLog{Enabled: true, SlowThreshold: time.Second}, duration: time.Second, want: "level=WARN msg=req path=/a duration=1s request_id=\"\" slow=true"},
		{name: "slow and failed", log: contract.AccessLog{Enabled: true, SlowThreshold: time.Second}, failed: true, duration: time.Second, want: "level=ERROR msg=req path=/a duration=1s request_id=\"\" slow=true"},
		{name: "off", log: contract.AccessLog{SlowThreshold: time.Second}, failed: true},
		{name: "off but slow", log: contract.AccessLog{SlowThreshold: time.Second}, duration: time.Second, want: "level=WARN msg=req path=/a duration=1s request_id=\"\" slow=true"},
		{name: "no threshold", log: contract.AccessLog{Enabled: true}, duration: time.Hour, want: "level=INFO msg=req path=/a duration=1h0m0s request_id=\"\""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			logger.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
			tt.log.Log(context.Background(), "req", tt.failed, tt.duration, "path", "/a")
			_, got, _ := strings.Cut(strings.TrimSpace(logs.String()), " ") // without the time
			if got != tt.want {
				t.Errorf("record = %q, want %q", got, tt.want)
			}
		})
	}
}
