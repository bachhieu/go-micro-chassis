package admin

import (
	"context"
	"strings"
	"testing"

	"github.com/bachhieu/go-micro-chassis/logger"
)

func TestDefaultAddrIsLocalhost(t *testing.T) {
	t.Parallel()

	s := New(nil, WithConfig(Config{}), WithLogger(logger.Nop()))
	if err := s.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := s.cfg.Addr; got != DefaultAddr || !strings.HasPrefix(got, "127.0.0.1:") {
		t.Errorf("addr = %q, want %q", got, DefaultAddr)
	}
}
