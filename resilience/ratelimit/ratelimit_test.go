package ratelimit

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestLimiterBurstThenLimited(t *testing.T) {
	l, err := New(Config{Rate: 1, Burst: 2})
	if err != nil {
		t.Fatal(err)
	}
	got := []bool{l.Allow(), l.Allow(), l.Allow()}
	if !got[0] || !got[1] || got[2] {
		t.Fatalf("Allow x3 = %v, want 2 allowed then limited", got)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if err := l.Wait(ctx); !errors.Is(err, ErrLimited) {
		t.Fatalf("Wait = %v, want ErrLimited: the next token comes after the deadline", err)
	}
}

func TestLimiterWaitCancelled(t *testing.T) {
	l, _ := New(Config{Rate: 1, Burst: 1})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := l.Wait(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Wait = %v, want context.Canceled", err)
	}
}

func TestKeyedSeparatesKeysAndForgetsIdleOnes(t *testing.T) {
	k, err := NewKeyed(Config{Rate: 1, Burst: 1}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1000, 0)
	k.now = func() time.Time { return now }

	if !k.Allow("a") || k.Allow("a") {
		t.Fatal("a: want 1 allowed then limited")
	}
	if !k.Allow("b") {
		t.Fatal("b has its own bucket")
	}
	now = now.Add(2 * time.Minute)
	k.Allow("c") // sweeps a and b
	if k.Len() != 1 {
		t.Fatalf("Len = %d after the idle TTL, want 1", k.Len())
	}
}

func TestValidate(t *testing.T) {
	if _, err := New(Config{}); err == nil {
		t.Fatal("New accepted an empty config")
	}
	if _, err := NewKeyed(Config{Rate: 1, Burst: 10}, time.Second); err == nil {
		t.Fatal("NewKeyed accepted a TTL shorter than the refill time")
	}
}
