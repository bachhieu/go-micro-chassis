package bulkhead_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/bachhieu/go-micro-chassis/resilience/bulkhead"
)

func TestBulkheadShedsWhenFull(t *testing.T) {
	bh, err := bulkhead.New("dep", bulkhead.Config{MaxConcurrent: 1, MaxWait: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	started, release := make(chan struct{}), make(chan struct{})
	done := make(chan error)
	go func() {
		done <- bh.Do(ctx, func(context.Context) error {
			close(started)
			<-release
			return nil
		})
	}()
	<-started

	called := false
	if err := bh.Do(ctx, func(context.Context) error { called = true; return nil }); !errors.Is(err, bulkhead.ErrFull) || called {
		t.Fatalf("Do while full = %v, called = %v; want ErrFull without a call", err, called)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := bh.Do(ctx, func(context.Context) error { return nil }); err != nil {
		t.Fatalf("Do after release = %v", err)
	}
}

func TestBulkheadWaitsForSlotAndHonorsContext(t *testing.T) {
	bh, _ := bulkhead.New("dep", bulkhead.Config{MaxConcurrent: 1, MaxWait: time.Second})
	release := make(chan struct{})
	started := make(chan struct{})
	go func() {
		_ = bh.Do(context.Background(), func(context.Context) error { close(started); <-release; return nil })
	}()
	<-started

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := bh.Do(ctx, func(context.Context) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("Do with a cancelled context = %v, want context.Canceled", err)
	}

	go func() { time.Sleep(5 * time.Millisecond); close(release) }()
	if err := bh.Do(context.Background(), func(context.Context) error { return nil }); err != nil {
		t.Fatalf("Do = %v; want it to get the slot once freed", err)
	}
}

func TestBulkheadFailsFastWithoutWait(t *testing.T) {
	bh, _ := bulkhead.New("dep", bulkhead.Config{MaxConcurrent: 1})
	release := make(chan struct{})
	started := make(chan struct{})
	go func() {
		_ = bh.Do(context.Background(), func(context.Context) error { close(started); <-release; return nil })
	}()
	<-started
	defer close(release)
	if err := bh.Do(context.Background(), func(context.Context) error { return nil }); !errors.Is(err, bulkhead.ErrFull) {
		t.Fatalf("Do = %v, want ErrFull", err)
	}
	if _, err := bulkhead.New("x", bulkhead.Config{}); err == nil {
		t.Fatal("New accepted an empty config")
	}
}
