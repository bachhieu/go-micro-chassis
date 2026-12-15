package timeout_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bachhieu/go-micro-chassis/resilience/retry"
	"github.com/bachhieu/go-micro-chassis/resilience/timeout"
)

// wait blocks until ctx ends and returns its error, like a dependency that
// honours its context but never answers.
func wait(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}

func TestDoWrapsItsOwnTimeout(t *testing.T) {
	errIO := errors.New("read: i/o timeout")
	tests := []struct {
		name string
		fn   func(ctx context.Context) error
		also error
	}{
		{name: "context error", fn: wait, also: context.DeadlineExceeded},
		{name: "other error", fn: func(ctx context.Context) error { <-ctx.Done(); return errIO }, also: errIO},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				err := timeout.Do(context.Background(), time.Second, tt.fn)
				if !errors.Is(err, timeout.ErrTimeout) || !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, tt.also) {
					t.Errorf("Do = %v; want ErrTimeout, DeadlineExceeded and %v", err, tt.also)
				}
				if d := time.Since(start); d != time.Second {
					t.Errorf("Do took %s, want 1s", d)
				}
			})
		})
	}
}

// The timeout never extends the deadline of the caller, and the end of
// the caller's context is not reported as this call's timeout.
func TestDoKeepsTheCallerDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		start := time.Now()
		err := timeout.Do(ctx, time.Hour, wait)
		if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, timeout.ErrTimeout) {
			t.Fatalf("Do = %v; want the caller's DeadlineExceeded, not ErrTimeout", err)
		}
		if d := time.Since(start); d != time.Second {
			t.Fatalf("Do took %s, want the caller's 1s", d)
		}
	})
}

func TestDoPassesThroughOtherResults(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := timeout.Do(ctx, time.Hour, wait); !errors.Is(err, context.Canceled) || errors.Is(err, timeout.ErrTimeout) {
		t.Fatalf("Do with a cancelled context = %v; want context.Canceled only", err)
	}

	errBad := errors.New("bad request")
	if err := timeout.Do(context.Background(), time.Hour, func(context.Context) error { return errBad }); err != errBad { //nolint:errorlint // the error itself
		t.Fatalf("Do = %v, want errBad unchanged", err)
	}
	v, err := timeout.DoValue(context.Background(), time.Hour, func(context.Context) (int, error) { return 42, nil })
	if err != nil || v != 42 {
		t.Fatalf("DoValue = %d, %v; want 42, nil", v, err)
	}

	called := false
	if err := timeout.Do(context.Background(), 0, func(context.Context) error { called = true; return nil }); err == nil || called {
		t.Fatalf("Do with a zero timeout = %v, called = %v; want an error without a call", err, called)
	}
}

func TestReserveKeepsTimeForTheRest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()

		rctx, rcancel := timeout.Reserve(ctx, 200*time.Millisecond)
		defer rcancel()
		start := time.Now()
		<-rctx.Done()
		if d := time.Since(start); d != 800*time.Millisecond {
			t.Fatalf("reserved context ended after %s, want 800ms", d)
		}
		if !errors.Is(context.Cause(rctx), timeout.ErrTimeout) || ctx.Err() != nil {
			t.Fatalf("cause = %v, parent err = %v; want ErrTimeout with the parent still running", context.Cause(rctx), ctx.Err())
		}

		late, lcancel := timeout.Reserve(ctx, time.Hour)
		defer lcancel()
		if late.Err() == nil {
			t.Fatal("Reserve of more than is left returned a live context")
		}

		none, ncancel := timeout.Reserve(ctx, -time.Second)
		defer ncancel()
		if dl, _ := none.Deadline(); !dl.Equal(start.Add(800 * time.Millisecond).Add(200 * time.Millisecond)) {
			t.Fatalf("Reserve of a negative duration moved the deadline to %s", dl)
		}

		free, fcancel := timeout.Reserve(context.Background(), time.Second)
		defer fcancel()
		if _, ok := free.Deadline(); ok {
			t.Fatal("Reserve added a deadline to a context without one")
		}
	})
}

// Inside retry.Do, an attempt that ran out of its own timeout is retried
// while the request still has time.
func TestRetryRetriesTimedOutAttempts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		p := retry.Policy{MaxAttempts: 3, InitialInterval: time.Millisecond, MaxInterval: time.Millisecond, Multiplier: 1}
		calls := 0
		err := retry.Do(ctx, p, func(ctx context.Context) error {
			return timeout.Do(ctx, time.Second, func(ctx context.Context) error {
				calls++
				if calls == 1 {
					return wait(ctx)
				}
				return nil
			})
		})
		if err != nil || calls != 2 {
			t.Fatalf("Do = %v after %d calls; want success on the second", err, calls)
		}
	})
}
