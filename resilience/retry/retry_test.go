package retry_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/bachhieu/go-micro-chassis/resilience/retry"
)

var errTransient = errors.New("transient")

func fast(attempts int) retry.Policy {
	return retry.Policy{MaxAttempts: attempts, InitialInterval: time.Millisecond, MaxInterval: 2 * time.Millisecond, Multiplier: 2}
}

func TestDoSucceedsAfterTransientErrors(t *testing.T) {
	calls := 0
	var retried []int
	err := retry.Do(context.Background(), fast(5), func(context.Context) error {
		calls++
		if calls < 3 {
			return errTransient
		}
		return nil
	}, retry.WithOnRetry(func(attempt int, err error, _ time.Duration) {
		if !errors.Is(err, errTransient) {
			t.Errorf("OnRetry err = %v", err)
		}
		retried = append(retried, attempt)
	}))
	if err != nil {
		t.Fatalf("Do = %v", err)
	}
	if calls != 3 || len(retried) != 2 || retried[0] != 1 || retried[1] != 2 {
		t.Fatalf("calls = %d, retried = %v; want 3 calls, retries after attempts [1 2]", calls, retried)
	}
}

func TestDoExhausted(t *testing.T) {
	calls := 0
	err := retry.Do(context.Background(), fast(3), func(context.Context) error {
		calls++
		return errTransient
	})
	if !errors.Is(err, retry.ErrExhausted) || !errors.Is(err, errTransient) {
		t.Fatalf("Do = %v; want ErrExhausted wrapping the last error", err)
	}
	if calls != 3 {
		t.Fatalf("calls = %d, want 3", calls)
	}
}

func TestDoStopsOnPermanentAndRetryIf(t *testing.T) {
	errBad := errors.New("bad request")
	cases := map[string]struct {
		op   func(context.Context) error
		opts []retry.Option
	}{
		"permanent": {op: func(context.Context) error { return retry.Permanent(errBad) }},
		"retry if": {
			op:   func(context.Context) error { return errBad },
			opts: []retry.Option{retry.WithRetryIf(func(err error) bool { return !errors.Is(err, errBad) })},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			calls := 0
			err := retry.Do(context.Background(), fast(5), func(ctx context.Context) error {
				calls++
				return tc.op(ctx)
			}, tc.opts...)
			if err != errBad { //nolint:errorlint // the error itself, without the mark
				t.Fatalf("Do = %v, want errBad unwrapped", err)
			}
			if calls != 1 {
				t.Fatalf("calls = %d, want 1", calls)
			}
		})
	}
}

func TestDoStopsWhenContextEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	err := retry.Do(ctx, fast(10), func(context.Context) error {
		calls++
		cancel()
		return errTransient
	})
	if !errors.Is(err, context.Canceled) || !errors.Is(err, errTransient) {
		t.Fatalf("Do = %v; want context.Canceled and the last error", err)
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
}

// A wait that would end after the deadline is not started: Do gives up at
// once instead of sleeping until the context expires.
func TestDoRespectsDeadlineBudget(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	p := retry.Policy{MaxAttempts: 5, InitialInterval: time.Hour, MaxInterval: time.Hour, Multiplier: 1}
	start := time.Now()
	err := retry.Do(ctx, p, func(context.Context) error { return errTransient })
	if !errors.Is(err, retry.ErrExhausted) {
		t.Fatalf("Do = %v, want ErrExhausted", err)
	}
	if d := time.Since(start); d > 40*time.Millisecond {
		t.Fatalf("Do took %s; it should not wait", d)
	}
}

func TestDoValue(t *testing.T) {
	calls := 0
	v, err := retry.DoValue(context.Background(), fast(3), func(context.Context) (int, error) {
		calls++
		if calls == 1 {
			return 0, errTransient
		}
		return 42, nil
	})
	if err != nil || v != 42 {
		t.Fatalf("DoValue = %d, %v; want 42, nil", v, err)
	}
}

func TestPolicyValidate(t *testing.T) {
	if err := retry.DefaultPolicy().Validate(); err != nil {
		t.Fatalf("DefaultPolicy invalid: %v", err)
	}
	bad := retry.Policy{MaxAttempts: 0, InitialInterval: 0, MaxInterval: -1, Multiplier: 0.5, Jitter: 2, MaxElapsed: -1}
	if err := bad.Validate(); err == nil {
		t.Fatal("Validate accepted a bad policy")
	}
	if err := retry.Do(context.Background(), bad, func(context.Context) error { return nil }); err == nil {
		t.Fatal("Do ran with an invalid policy")
	}
	if retry.Permanent(nil) != nil || retry.IsPermanent(errTransient) || !retry.IsPermanent(retry.Permanent(errTransient)) {
		t.Fatal("Permanent/IsPermanent mismatch")
	}
}
