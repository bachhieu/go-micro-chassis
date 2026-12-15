package circuitbreaker_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/bachhieu/go-micro-chassis/logger"
	"github.com/bachhieu/go-micro-chassis/resilience/circuitbreaker"
)

var errDown = errors.New("down")

func newBreaker(t *testing.T, opts ...circuitbreaker.Option) *circuitbreaker.Breaker {
	t.Helper()
	cfg := circuitbreaker.Config{FailureThreshold: 2, OpenTimeout: 20 * time.Millisecond, HalfOpenRequests: 1}
	cb, err := circuitbreaker.New("dep", cfg, append([]circuitbreaker.Option{circuitbreaker.WithLogger(logger.Nop())}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	return cb
}

func fail(context.Context) error { return errDown }
func ok(context.Context) error   { return nil }

func TestBreakerOpensAndRecovers(t *testing.T) {
	var changes []string
	cb := newBreaker(t, circuitbreaker.WithOnStateChange(func(_ string, from, to circuitbreaker.State) {
		changes = append(changes, string(from)+">"+string(to))
	}))
	ctx := context.Background()

	for range 2 {
		if err := cb.Do(ctx, fail); !errors.Is(err, errDown) {
			t.Fatalf("Do = %v, want errDown", err)
		}
	}
	if cb.State() != circuitbreaker.StateOpen {
		t.Fatalf("state = %s after 2 failures, want open", cb.State())
	}
	called := false
	err := cb.Do(ctx, func(context.Context) error { called = true; return nil })
	if !errors.Is(err, circuitbreaker.ErrOpen) || called {
		t.Fatalf("Do while open = %v, called = %v; want ErrOpen without a call", err, called)
	}

	time.Sleep(30 * time.Millisecond)
	if cb.State() != circuitbreaker.StateHalfOpen {
		t.Fatalf("state = %s after the open timeout, want half-open", cb.State())
	}
	if err := cb.Do(ctx, ok); err != nil {
		t.Fatalf("probe = %v", err)
	}
	if cb.State() != circuitbreaker.StateClosed {
		t.Fatalf("state = %s after a good probe, want closed", cb.State())
	}
	want := []string{"closed>open", "open>half-open", "half-open>closed"}
	if len(changes) != len(want) {
		t.Fatalf("changes = %v, want %v", changes, want)
	}
	for i := range want {
		if changes[i] != want[i] {
			t.Fatalf("changes = %v, want %v", changes, want)
		}
	}
}

// A caller that cancels says nothing about the dependency.
func TestBreakerIgnoresCancellation(t *testing.T) {
	cb := newBreaker(t)
	for range 5 {
		_ = cb.Do(context.Background(), func(context.Context) error { return context.Canceled })
	}
	if cb.State() != circuitbreaker.StateClosed {
		t.Fatalf("state = %s, want closed", cb.State())
	}
}

func TestBreakerIsFailure(t *testing.T) {
	errNotFound := errors.New("not found")
	cb := newBreaker(t, circuitbreaker.WithIsFailure(func(err error) bool { return !errors.Is(err, errNotFound) }))
	for range 5 {
		_ = cb.Do(context.Background(), func(context.Context) error { return errNotFound })
	}
	if cb.State() != circuitbreaker.StateClosed {
		t.Fatalf("state = %s, want closed: not found is the caller's problem", cb.State())
	}
}

func TestExecuteReturnsValue(t *testing.T) {
	cb := newBreaker(t)
	v, err := circuitbreaker.Execute(context.Background(), cb, func(context.Context) (string, error) { return "v", nil })
	if err != nil || v != "v" {
		t.Fatalf("Execute = %q, %v", v, err)
	}
}

func TestConfigValidate(t *testing.T) {
	if err := circuitbreaker.DefaultConfig().Validate(); err != nil {
		t.Fatal(err)
	}
	if _, err := circuitbreaker.New("x", circuitbreaker.Config{}); err == nil {
		t.Fatal("New accepted an empty config")
	}
}
