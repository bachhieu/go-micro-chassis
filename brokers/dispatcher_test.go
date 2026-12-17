package brokers_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/bachhieu/go-micro-chassis/brokers"
)

type settled struct {
	mu       sync.Mutex
	outcomes map[string]brokers.Outcome
}

func (s *settled) settle(_ context.Context, msg *brokers.Message, o brokers.Outcome, _ error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outcomes[msg.ID] = o
}

func (s *settled) get(id string) (brokers.Outcome, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o, ok := s.outcomes[id]
	return o, ok
}

func TestDispatcherProcessesConcurrentlyAndDrainsOnStop(t *testing.T) {
	cfg := config("")
	cfg.Concurrency = 2
	running := make(chan struct{}, 2)
	release := make(chan struct{})
	p := newProcessor(t, func(context.Context, *brokers.Message) error {
		running <- struct{}{}
		<-release
		return nil
	}, cfg)
	s := &settled{outcomes: map[string]brokers.Outcome{}}
	d := brokers.NewDispatcher(p, s.settle)
	d.Start(context.Background())

	ctx := context.Background()
	for _, id := range []string{"a", "b"} {
		if err := d.Submit(ctx, &brokers.Message{ID: id, Topic: "t"}); err != nil {
			t.Fatal(err)
		}
	}
	<-running
	<-running // both run at once

	stopped := make(chan error)
	go func() { stopped <- d.Stop(context.Background()) }()
	time.Sleep(5 * time.Millisecond)
	if err := d.Submit(ctx, &brokers.Message{ID: "c"}); !errors.Is(err, brokers.ErrDispatcherClosed) {
		t.Fatalf("Submit after Stop = %v, want ErrDispatcherClosed", err)
	}
	close(release)
	if err := <-stopped; err != nil {
		t.Fatalf("Stop = %v", err)
	}
	for _, id := range []string{"a", "b"} {
		if o, ok := s.get(id); !ok || o != brokers.Ack {
			t.Fatalf("%s settled %v (%v), want ack: Stop waits for messages in flight", id, o, ok)
		}
	}
}

func TestDispatcherStopDeadlineAbandons(t *testing.T) {
	p := newProcessor(t, func(ctx context.Context, _ *brokers.Message) error {
		<-ctx.Done()
		return ctx.Err()
	}, config("dlq"))
	s := &settled{outcomes: map[string]brokers.Outcome{}}
	d := brokers.NewDispatcher(p, s.settle)
	d.Start(context.Background())
	if err := d.Submit(context.Background(), &brokers.Message{ID: "a", Topic: "t"}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if err := d.Stop(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Stop = %v, want the deadline error", err)
	}
	if o, _ := s.get("a"); o != brokers.Abandon {
		t.Fatalf("outcome = %s, want abandon", o)
	}
}

func TestDispatcherStopWithoutStart(t *testing.T) {
	p := newProcessor(t, func(context.Context, *brokers.Message) error { return nil }, config(""))
	d := brokers.NewDispatcher(p, func(context.Context, *brokers.Message, brokers.Outcome, error) {})
	if err := d.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
}
