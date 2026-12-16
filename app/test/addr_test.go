package app_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/bachhieu/go-micro-chassis/app/apperr"
)

// listenModule is a module with a configured address that runs until Stop.
type listenModule struct {
	name, addr string
	started    atomic.Bool
	stopped    atomic.Bool
	once       sync.Once
	done       chan struct{}
}

func listen(name, addr string) *listenModule {
	return &listenModule{name: name, addr: addr, done: make(chan struct{})}
}

func (m *listenModule) Name() string               { return m.name }
func (*listenModule) Category() string             { return "test" }
func (m *listenModule) ListenAddr() string         { return m.addr }
func (m *listenModule) Init(context.Context) error { return nil }
func (m *listenModule) Start(_ context.Context, ready func()) error {
	m.started.Store(true)
	ready()
	<-m.done
	return nil
}

func (m *listenModule) Stop(context.Context) error {
	m.stopped.Store(true)
	m.once.Do(func() { close(m.done) })
	return nil
}

func TestAddrConflicts(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		first, again string
		conflict     bool
	}{
		{name: "same address", first: ":8080", again: ":8080", conflict: true},
		{name: "wildcard and a host", first: ":8080", again: "127.0.0.1:8080", conflict: true},
		{name: "explicit wildcard", first: "0.0.0.0:8080", again: "[::]:8080", conflict: true},
		{name: "localhost is 127.0.0.1", first: "localhost:9090", again: "127.0.0.1:9090", conflict: true},
		{name: "other port", first: ":8080", again: ":9090"},
		{name: "two hosts, same port", first: "127.0.0.1:8080", again: "10.0.0.5:8080"},
		{name: "port 0", first: ":0", again: ":0"},
		{name: "no address", first: "", again: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			first := listen("http-main", tt.first)
			again := listen("http-admin", tt.again)
			a := newTestApp()
			_ = a.Register(first, again)
			done := runApp(context.Background(), a)
			if !tt.conflict {
				waitRunning(t, a)
				_ = a.Shutdown(context.Background())
				if err := result(t, done); err != nil {
					t.Fatalf("Run = %v, want no error", err)
				}
				return
			}
			err := result(t, done)
			want := &apperr.Error{Module: "http-admin", Phase: apperr.PhaseInit, Code: apperr.CodeAddrConflict}
			if !errors.Is(err, want) || !errors.Is(err, apperr.ErrAddrConflict) || !strings.Contains(err.Error(), `"http-main"`) {
				t.Fatalf("Run = %v, want an address conflict of http-admin with http-main", err)
			}
			if first.started.Load() || again.started.Load() {
				t.Error("a module started despite the conflict")
			}
			if !first.stopped.Load() || !again.stopped.Load() {
				t.Error("initialized modules were not stopped on rollback")
			}
		})
	}
}

func TestOptionalAddrConflictIsSkipped(t *testing.T) {
	t.Parallel()

	main := listen("http-main", ":8080")
	debug := listen("http-debug", ":8080")
	a := newTestApp()
	_ = a.Register(main)
	_ = a.RegisterOptional(debug)

	done := runApp(context.Background(), a)
	waitRunning(t, a)
	if got := a.Degraded(); !slices.Equal(got, []string{"http-debug"}) {
		t.Errorf("Degraded() = %v, want [http-debug]", got)
	}
	if debug.started.Load() {
		t.Error("the conflicting optional module started")
	}
	_ = a.Shutdown(context.Background())
	_ = result(t, done)
	if !debug.stopped.Load() {
		t.Error("the skipped module was initialized but not stopped")
	}
}
