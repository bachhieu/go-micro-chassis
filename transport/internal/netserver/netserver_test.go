package netserver

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/chassistest"
)

func TestMain(m *testing.M) { chassistest.VerifyTestMain(m) }

var errBackend = errors.New("backend failed")

// fakeBackend serves until Shutdown and then returns err from both calls.
type fakeBackend struct {
	stop chan struct{}
	err  error
}

func (b fakeBackend) Serve(_ context.Context, ln net.Listener) error {
	<-b.stop
	_ = ln.Close()
	return b.err
}

func (b fakeBackend) Shutdown(context.Context) error {
	close(b.stop)
	return b.err
}

func TestServeUntilShutdown(t *testing.T) {
	t.Parallel()

	tests := map[string]error{"clean": nil, "backend error": errBackend}
	for name, want := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := New("testserver", "test", "main")
			s.ChooseAddr("127.0.0.1:0")
			s.Use(fakeBackend{stop: make(chan struct{}), err: want})

			ready := make(chan struct{})
			done := make(chan error, 1)
			go func() { done <- s.Serve(context.Background(), func() { close(ready) }) }()
			<-ready
			if addr := s.Addr(); addr == "" || strings.HasSuffix(addr, ":0") {
				t.Errorf("Addr = %q, want the bound port", addr)
			}
			for call, err := range map[string]error{"Shutdown": s.Shutdown(context.Background()), "Serve": <-done} {
				if !errors.Is(err, want) {
					t.Errorf("%s = %v, want %v", call, err, want)
				}
				if err != nil && !strings.HasPrefix(err.Error(), "testserver main: ") {
					t.Errorf("%s error %q does not name the server", call, err)
				}
			}
		})
	}
}

func TestWithoutBackend(t *testing.T) {
	t.Parallel()

	s := New("testserver", "test", "main")
	if err := s.Serve(context.Background(), func() { t.Error("ready called") }); err == nil {
		t.Error("Serve before Init returned nil")
	}
	if err := s.Shutdown(context.Background()); err != nil {
		t.Errorf("Shutdown before Init = %v", err)
	}
}

func TestChooseAddr(t *testing.T) {
	t.Parallel()

	withApp := app.ContextWithConfig(context.Background(), app.Config{Addr: ":3"})
	tests := map[string]struct {
		fixed, configured string
		ctx               context.Context
		want              string
	}{
		"SetAddr wins":  {fixed: ":1", configured: ":2", ctx: withApp, want: ":1"},
		"then config":   {configured: ":2", ctx: withApp, want: ":2"},
		"then app.addr": {ctx: withApp, want: ":3"},
		"then default":  {ctx: context.Background(), want: ":4"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := New("testserver", "test", "main")
			s.SetAddr(tt.fixed)
			if got := s.ChooseAddr(tt.configured, AppAddr(tt.ctx), ":4"); got != tt.want {
				t.Errorf("ChooseAddr = %q, want %q", got, tt.want)
			}
		})
	}
}
