package admin

import (
	"context"
	"strings"
	"testing"
)

func TestDefaultAddrIsLocalhost(t *testing.T) {
	t.Parallel()

	s := New(nil, WithConfig(Config{}))
	if err := s.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := s.cfg.Addr; got != DefaultAddr || !strings.HasPrefix(got, "127.0.0.1:") {
		t.Errorf("addr = %q, want %q", got, DefaultAddr)
	}
}
