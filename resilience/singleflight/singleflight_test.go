package singleflight_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bachhieu/go-micro-chassis/app/apperr"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/resilience/singleflight"
)

func TestMain(m *testing.M) { chassistest.VerifyTestMain(m) }

type result struct {
	v      int
	shared bool
	err    error
}

// start runs Do in a goroutine and returns the channel of its result.
func start(ctx context.Context, g *singleflight.Group[int], key string, fn func(context.Context) (int, error)) <-chan result {
	ch := make(chan result, 1)
	go func() {
		v, shared, err := g.Do(ctx, key, fn)
		ch <- result{v, shared, err}
	}()
	return ch
}

func TestDoCoalescesConcurrentCalls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var g singleflight.Group[int]
		var calls atomic.Int32
		release := make(chan struct{})
		fn := func(context.Context) (int, error) {
			calls.Add(1)
			<-release
			return 42, nil
		}

		results := make([]<-chan result, 5)
		for i := range results {
			results[i] = start(context.Background(), &g, "user:1", fn)
			synctest.Wait()
		}
		other := start(context.Background(), &g, "user:2", fn)
		synctest.Wait()
		close(release)

		for _, ch := range results {
			if r := <-ch; r.err != nil || r.v != 42 || !r.shared {
				t.Errorf("Do = %+v; want 42, shared, nil", r)
			}
		}
		if r := <-other; r.err != nil || r.v != 42 || r.shared {
			t.Errorf("Do for another key = %+v; want 42, not shared", r)
		}
		if n := calls.Load(); n != 2 {
			t.Fatalf("fn called %d times, want once per key", n)
		}
	})
}

// A caller that gives up gets its own error, while the shared call keeps
// running for the others.
func TestDoCallerCancelDoesNotCancelSharedCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var g singleflight.Group[int]
		release := make(chan struct{})
		callCtxs := make(chan context.Context, 1)
		fn := func(ctx context.Context) (int, error) {
			callCtxs <- ctx
			<-release
			return 7, ctx.Err()
		}

		type key struct{}
		ctx, cancel := context.WithCancel(context.WithValue(context.Background(), key{}, "req-1"))
		first := start(ctx, &g, "k", fn)
		synctest.Wait()
		second := start(context.Background(), &g, "k", fn)
		synctest.Wait()

		cancel()
		if r := <-first; !errors.Is(r.err, context.Canceled) {
			t.Fatalf("cancelled caller got %+v, want context.Canceled", r)
		}
		callCtx := <-callCtxs
		synctest.Wait()
		if callCtx.Err() != nil || callCtx.Value(key{}) != "req-1" {
			t.Fatalf("shared call context: err = %v, value = %v; want live with the first caller's values", callCtx.Err(), callCtx.Value(key{}))
		}
		close(release)
		if r := <-second; r.err != nil || r.v != 7 {
			t.Fatalf("other caller got %+v, want 7, nil", r)
		}
	})
}

// The shared call keeps the deadline of the caller that started it.
func TestDoKeepsTheFirstCallerDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var g singleflight.Group[int]
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		want, _ := ctx.Deadline()
		deadlines := make(chan time.Time, 1)
		_, _, err := g.Do(ctx, "k", func(ctx context.Context) (int, error) {
			d, _ := ctx.Deadline()
			deadlines <- d
			<-ctx.Done()
			return 0, ctx.Err()
		})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Do = %v, want DeadlineExceeded", err)
		}
		if got := <-deadlines; !got.Equal(want) {
			t.Fatalf("shared call deadline = %v, want %v", got, want)
		}
	})
}

func TestDoSharesPanicAsError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var g singleflight.Group[int]
		release := make(chan struct{})
		fn := func(context.Context) (int, error) {
			<-release
			panic("boom")
		}
		first := start(context.Background(), &g, "k", fn)
		synctest.Wait()
		second := start(context.Background(), &g, "k", fn)
		synctest.Wait()
		close(release)

		for _, ch := range []<-chan result{first, second} {
			r := <-ch
			var ae *apperr.Error
			if !errors.Is(r.err, apperr.ErrPanic) || !errors.As(r.err, &ae) || ae.Code != apperr.CodePanic || len(ae.Stack) == 0 {
				t.Errorf("Do after a panic = %+v; want an *apperr.Error with CodePanic and a stack", r)
			}
		}
	})
}

func TestDoSharesErrorsAndForgetStartsANewCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var g singleflight.Group[int]
		errDown := errors.New("down")
		release := make(chan struct{})
		var calls atomic.Int32
		fn := func(context.Context) (int, error) {
			calls.Add(1)
			<-release
			return 0, errDown
		}
		first := start(context.Background(), &g, "k", fn)
		synctest.Wait()
		g.Forget("k")
		second := start(context.Background(), &g, "k", fn)
		synctest.Wait()
		close(release)

		for _, ch := range []<-chan result{first, second} {
			if r := <-ch; !errors.Is(r.err, errDown) || r.shared {
				t.Errorf("Do = %+v; want errDown from its own call", r)
			}
		}
		if n := calls.Load(); n != 2 {
			t.Fatalf("fn called %d times, want 2 after Forget", n)
		}
	})
}

func TestDoWithEndedContextDoesNotCall(t *testing.T) {
	var g singleflight.Group[int]
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	called := false
	_, _, err := g.Do(ctx, "k", func(context.Context) (int, error) { called = true; return 0, nil })
	if !errors.Is(err, context.Canceled) || called {
		t.Fatalf("Do = %v, called = %v; want context.Canceled without a call", err, called)
	}
}
