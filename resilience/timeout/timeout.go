// Package timeout bounds the time one call to a dependency may take,
// within the deadline the caller already has.
//
//	err := timeout.Do(ctx, 500*time.Millisecond, func(ctx context.Context) error {
//		return client.Call(ctx, req)
//	})
//	if errors.Is(err, timeout.ErrTimeout) { ... } // this call was too slow
//
// A timeout never extends the deadline of ctx: the call gets the earlier of
// the two. Inside retry.Do, a call that ran out of its own timeout is
// retried like any other error while the deadline of the request, which
// retry checks, has time left.
package timeout

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// ErrTimeout means the call ran out of the time Do or Reserve gave it,
// before the deadline of the caller's context. It wraps
// context.DeadlineExceeded, so code that checks for that also sees it.
var ErrTimeout = fmt.Errorf("timeout: %w", context.DeadlineExceeded)

// Do calls fn with a context that ends after d, or at the deadline of ctx
// if that comes first, and returns the error of fn:
//   - wrapped with ErrTimeout when fn failed after d ran out, so callers can
//     tell this call was too slow;
//   - unchanged otherwise, including when ctx itself ended.
//
// Do does not abandon fn: it returns when fn does, so fn must honour its
// context. It returns an error, without calling fn, if d is not positive.
func Do(ctx context.Context, d time.Duration, fn func(ctx context.Context) error) error {
	_, err := DoValue(ctx, d, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, fn(ctx)
	})
	return err
}

// DoValue is Do for a call that returns a value.
func DoValue[T any](ctx context.Context, d time.Duration, fn func(ctx context.Context) (T, error)) (T, error) {
	if d <= 0 {
		var zero T
		return zero, fmt.Errorf("timeout: duration must be > 0, got %s", d)
	}
	cctx, cancel := context.WithTimeoutCause(ctx, d, ErrTimeout)
	defer cancel()
	v, err := fn(cctx)
	return v, classify(ctx, cctx, d, err)
}

// Reserve returns a context whose deadline is that of ctx minus d, keeping
// d for the work left after the call, such as a fallback or writing the
// response. If d is not left, the context has already ended. When it ends
// before ctx, its cause is ErrTimeout. Without a deadline on ctx, or with
// d not positive, Reserve adds none.
//
//	cctx, cancel := timeout.Reserve(ctx, 100*time.Millisecond)
//	defer cancel()
//	v, err := client.Get(cctx, key)
//	if errors.Is(err, timeout.ErrTimeout) { v = fallback } // still 100ms left
func Reserve(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	deadline, ok := ctx.Deadline()
	if !ok || d <= 0 {
		return context.WithCancel(ctx)
	}
	return context.WithDeadlineCause(ctx, deadline.Add(-d), ErrTimeout)
}

// classify wraps err with ErrTimeout when the deadline of cctx, and not
// the end of ctx, stopped the call.
func classify(ctx, cctx context.Context, d time.Duration, err error) error {
	switch {
	case err == nil || ctx.Err() != nil || !errors.Is(context.Cause(cctx), ErrTimeout):
		return err
	case err == context.DeadlineExceeded || err == ErrTimeout: //nolint:errorlint // only the bare error, to avoid repeating it
		return fmt.Errorf("%w after %s", ErrTimeout, d)
	default:
		return fmt.Errorf("%w after %s: %w", ErrTimeout, d, err)
	}
}
