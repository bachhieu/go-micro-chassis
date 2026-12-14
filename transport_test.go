package chassis

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestMockTransport(t *testing.T) {
	t.Parallel()

	t.Run("serves until shutdown", func(t *testing.T) {
		t.Parallel()
		m := &MockTransport{}
		if m.Name() != "mock" {
			t.Errorf("Name = %q, want mock", m.Name())
		}
		ready := make(chan struct{})
		done := make(chan error, 1)
		go func() { done <- m.Serve(context.Background(), func() { close(ready) }) }()
		<-ready
		if err := m.Shutdown(context.Background()); err != nil {
			t.Fatal(err)
		}
		if err := m.Shutdown(context.Background()); err != nil {
			t.Fatalf("second Shutdown = %v", err)
		}
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("Serve = %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("Serve did not return after Shutdown")
		}
		if !m.Served() || !m.ShutDown() {
			t.Errorf("Served = %v, ShutDown = %v", m.Served(), m.ShutDown())
		}
	})

	t.Run("serve error", func(t *testing.T) {
		t.Parallel()
		boom := errors.New("address in use")
		m := &MockTransport{Label: "http", ServeErr: boom}
		if err := m.Serve(context.Background(), func() { t.Error("ready called") }); !errors.Is(err, boom) {
			t.Fatalf("Serve = %v, want %v", err, boom)
		}
		if m.Name() != "http" {
			t.Errorf("Name = %q, want http", m.Name())
		}
	})

	t.Run("ctx cancel aborts", func(t *testing.T) {
		t.Parallel()
		m := &MockTransport{}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := m.Serve(ctx, func() {}); !errors.Is(err, context.Canceled) {
			t.Fatalf("Serve = %v, want context.Canceled", err)
		}
	})

	t.Run("shutdown before serve", func(t *testing.T) {
		t.Parallel()
		m := &MockTransport{}
		_ = m.Shutdown(context.Background())
		if err := m.Serve(context.Background(), func() {}); err != nil {
			t.Fatalf("Serve after Shutdown = %v", err)
		}
	})
}
