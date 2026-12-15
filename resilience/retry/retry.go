// Package retry retries an operation with exponential backoff and jitter
// until it succeeds, fails with an error that is not worth retrying, runs
// out of attempts or runs out of time.
//
//	err := retry.Do(ctx, retry.DefaultPolicy(), func(ctx context.Context) error {
//		return client.Call(ctx, req)
//	}, retry.WithRetryIf(isTransient))
//
// The time budget is the smaller of Policy.MaxElapsed and the deadline of
// ctx: Do does not start a wait that would end after it, so a request with
// 2s left does not sleep 5s before giving up.
package retry

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cenkalti/backoff/v7"
)

// ErrExhausted means the operation still failed after the last attempt
// the policy allows, or the time budget left no room for another one. The
// error returned with it also wraps the last error of the operation.
var ErrExhausted = errors.New("retry: attempts exhausted")

// Policy says how often and how fast to retry.
type Policy struct {
	// MaxAttempts counts every call, the first one included; 1 disables
	// retries.
	MaxAttempts int `koanf:"max_attempts"`
	// InitialInterval is the wait before the second attempt.
	InitialInterval time.Duration `koanf:"initial_interval"`
	// MaxInterval caps one wait.
	MaxInterval time.Duration `koanf:"max_interval"`
	// Multiplier grows the wait after each attempt (>= 1).
	Multiplier float64 `koanf:"multiplier"`
	// Jitter randomizes each wait by +/- this fraction (0 to 1), so that
	// clients failing together do not retry together.
	Jitter float64 `koanf:"jitter"`
	// MaxElapsed bounds the total time spent, waits included; 0 leaves only
	// the deadline of the context.
	MaxElapsed time.Duration `koanf:"max_elapsed"`
}

// DefaultPolicy returns 3 attempts, waits from 100ms doubling up to 5s with
// 50% jitter, and a 30s budget.
func DefaultPolicy() Policy {
	return Policy{
		MaxAttempts:     3,
		InitialInterval: 100 * time.Millisecond,
		MaxInterval:     5 * time.Second,
		Multiplier:      2,
		Jitter:          0.5,
		MaxElapsed:      30 * time.Second,
	}
}

// Validate reports a policy that cannot run.
func (p Policy) Validate() error {
	var errs []error
	if p.MaxAttempts < 1 {
		errs = append(errs, errors.New("max_attempts must be >= 1"))
	}
	if p.InitialInterval <= 0 {
		errs = append(errs, errors.New("initial_interval must be > 0"))
	}
	if p.MaxInterval < p.InitialInterval {
		errs = append(errs, errors.New("max_interval must be >= initial_interval"))
	}
	if p.Multiplier < 1 {
		errs = append(errs, errors.New("multiplier must be >= 1"))
	}
	if p.Jitter < 0 || p.Jitter > 1 {
		errs = append(errs, errors.New("jitter must be between 0 and 1"))
	}
	if p.MaxElapsed < 0 {
		errs = append(errs, errors.New("max_elapsed must be >= 0"))
	}
	return errors.Join(errs...)
}

type permanentError struct{ err error }

func (e *permanentError) Error() string { return e.err.Error() }
func (e *permanentError) Unwrap() error { return e.err }

// Permanent marks err as not worth retrying: Do returns it at once,
// without the mark. A nil err stays nil.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return &permanentError{err: err}
}

// IsPermanent reports whether err, or an error it wraps, was marked with
// Permanent.
func IsPermanent(err error) bool {
	var p *permanentError
	return errors.As(err, &p)
}

type options struct {
	retryIf func(error) bool
	onRetry func(attempt int, err error, wait time.Duration)
}

// Option configures one Do call.
type Option func(*options)

// WithRetryIf retries only the errors for which fn returns true; the
// others are returned at once, as if marked Permanent. By default every
// error is retried except Permanent ones and the cancellation or deadline
// of the context given to Do. An attempt that ran out of its own timeout
// (timeout.ErrTimeout) is retried while the context given to Do has time
// left.
func WithRetryIf(fn func(err error) bool) Option {
	return func(o *options) { o.retryIf = fn }
}

// WithOnRetry calls fn before each wait with the number of the attempt
// that failed (1 for the first call), its error and the wait, e.g. to log
// or count retries.
func WithOnRetry(fn func(attempt int, err error, wait time.Duration)) Option {
	return func(o *options) { o.onRetry = fn }
}

// Do calls op until it returns nil or Do gives up, and returns nil or the
// reason it gave up:
//   - the error of op, unwrapped, when op returned a Permanent error or one
//     WithRetryIf rejects;
//   - an error wrapping ErrExhausted and the last error of op when the
//     attempts or the time budget ran out;
//   - an error wrapping the cause of ctx and the last error of op when ctx
//     ended.
//
// Do returns an error wrapping the policy's problem if it is invalid.
func Do(ctx context.Context, p Policy, op func(ctx context.Context) error, opts ...Option) error {
	_, err := DoValue(ctx, p, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, op(ctx)
	}, opts...)
	return err
}

// DoValue is Do for an operation that returns a value: it returns the
// value of the call that succeeded.
func DoValue[T any](ctx context.Context, p Policy, op func(ctx context.Context) (T, error), opts ...Option) (T, error) {
	var zero T
	if err := p.Validate(); err != nil {
		return zero, fmt.Errorf("retry: invalid policy: %w", err)
	}
	o := options{}
	for _, opt := range opts {
		opt(&o)
	}

	attempt := 0
	operation := func() (T, error) {
		attempt++
		v, err := op(ctx)
		if err == nil {
			return v, nil
		}
		if IsPermanent(err) || ctx.Err() != nil || (o.retryIf != nil && !o.retryIf(err)) {
			return v, backoff.Permanent(err)
		}
		return v, err
	}

	b := backoff.NewExponentialBackOff()
	b.InitialInterval = p.InitialInterval
	b.MaxInterval = p.MaxInterval
	b.Multiplier = p.Multiplier
	b.RandomizationFactor = p.Jitter

	retryOpts := []backoff.RetryOption{
		backoff.WithBackOff(b),
		backoff.WithMaxTries(uint(p.MaxAttempts)),
		backoff.WithMaxElapsedTime(budget(ctx, p.MaxElapsed)),
	}
	if o.onRetry != nil {
		retryOpts = append(retryOpts, backoff.WithNotify(func(err error, wait time.Duration) {
			o.onRetry(attempt, err, wait)
		}))
	}

	v, err := backoff.Retry(ctx, operation, retryOpts...)
	if err == nil {
		return v, nil
	}
	return v, classify(ctx, attempt, err)
}

// budget is the time Do may spend: the policy's MaxElapsed, shortened to
// the deadline of ctx. A zero result disables the limit in backoff, so an
// expired deadline becomes 1ns, which leaves room for no wait.
func budget(ctx context.Context, maxElapsed time.Duration) time.Duration {
	deadline, ok := ctx.Deadline()
	if !ok {
		return maxElapsed
	}
	left := max(time.Until(deadline), time.Nanosecond)
	if maxElapsed == 0 || left < maxElapsed {
		return left
	}
	return maxElapsed
}

// classify maps the result of backoff.Retry to the errors Do documents.
func classify(ctx context.Context, attempts int, err error) error {
	re := backoff.AsRetryError(err)
	if re == nil {
		return err
	}
	last := re.LastErr
	if p, ok := last.(*permanentError); ok { //nolint:errorlint // strip only the outer mark
		last = p.err
	}
	switch {
	case errors.Is(re.Cause, backoff.ErrPermanent):
		if cause := context.Cause(ctx); cause != nil {
			return fmt.Errorf("retry: after %d attempts: %w: %w", attempts, cause, last)
		}
		return last
	case errors.Is(re.Cause, backoff.ErrExhausted), errors.Is(re.Cause, backoff.ErrMaxElapsedTime):
		return fmt.Errorf("%w after %d attempts: %w", ErrExhausted, attempts, last)
	default: // the context ended
		return fmt.Errorf("retry: after %d attempts: %w: %w", attempts, re.Cause, last)
	}
}
