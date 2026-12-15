// Package circuitbreaker stops calling a dependency that keeps failing, so
// that callers fail fast instead of piling up on timeouts, and probes it
// again after a pause.
//
//	cb, err := circuitbreaker.New("payments", circuitbreaker.DefaultConfig())
//	err = cb.Do(ctx, func(ctx context.Context) error {
//		return payments.Charge(ctx, req)
//	})
//	if errors.Is(err, circuitbreaker.ErrOpen) { ... } // not called
//
// Closed, it counts consecutive failures and opens at FailureThreshold.
// Open, it rejects every call with ErrOpen for OpenTimeout. Half-open, it
// lets HalfOpenRequests calls through: one failure opens it again, that
// many successes close it.
package circuitbreaker

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/sony/gobreaker/v2"

	"github.com/bachhieu/go-micro-chassis/logger"
)

// ErrOpen means the breaker rejected the call without running it: it is
// open, or half-open with all its probe calls in flight.
var ErrOpen = errors.New("circuitbreaker: open")

// Config configures a breaker.
type Config struct {
	// FailureThreshold is the number of consecutive failures that opens
	// the breaker.
	FailureThreshold uint32 `koanf:"failure_threshold"`
	// OpenTimeout is how long the breaker stays open before it lets probe
	// calls through.
	OpenTimeout time.Duration `koanf:"open_timeout"`
	// HalfOpenRequests is the number of probe calls allowed while
	// half-open; that many successes close the breaker.
	HalfOpenRequests uint32 `koanf:"half_open_requests"`
	// Interval clears the failure count periodically while closed; 0 clears
	// it only on a success.
	Interval time.Duration `koanf:"interval"`
}

// DefaultConfig opens after 5 consecutive failures, for 30s, then lets one
// probe call through.
func DefaultConfig() Config {
	return Config{FailureThreshold: 5, OpenTimeout: 30 * time.Second, HalfOpenRequests: 1}
}

// Validate reports a config that cannot run.
func (c Config) Validate() error {
	var errs []error
	if c.FailureThreshold < 1 {
		errs = append(errs, errors.New("failure_threshold must be >= 1"))
	}
	if c.OpenTimeout <= 0 {
		errs = append(errs, errors.New("open_timeout must be > 0"))
	}
	if c.HalfOpenRequests < 1 {
		errs = append(errs, errors.New("half_open_requests must be >= 1"))
	}
	if c.Interval < 0 {
		errs = append(errs, errors.New("interval must be >= 0"))
	}
	return errors.Join(errs...)
}

// State is the state of a breaker.
type State string

// States of a breaker.
const (
	StateClosed   State = "closed"
	StateOpen     State = "open"
	StateHalfOpen State = "half-open"
)

func stateOf(s gobreaker.State) State {
	switch s {
	case gobreaker.StateOpen:
		return StateOpen
	case gobreaker.StateHalfOpen:
		return StateHalfOpen
	default:
		return StateClosed
	}
}

type options struct {
	log           logger.Logger
	isFailure     func(error) bool
	onStateChange func(name string, from, to State)
}

// Option configures a breaker.
type Option func(*options)

// WithLogger sets the logger of state changes; the default is
// logger.Default().
func WithLogger(l logger.Logger) Option {
	return func(o *options) {
		if l != nil {
			o.log = l
		}
	}
}

// WithIsFailure decides which errors count as failures of the dependency;
// the others count as successes. By default every error counts, except
// context.Canceled: a caller that gave up says nothing about the
// dependency. A context deadline does count, since a slow dependency is
// what the breaker is for.
func WithIsFailure(fn func(err error) bool) Option {
	return func(o *options) { o.isFailure = fn }
}

// WithOnStateChange calls fn on every state change, after it is logged,
// e.g. to export the state as a metric.
func WithOnStateChange(fn func(name string, from, to State)) Option {
	return func(o *options) { o.onStateChange = fn }
}

// Breaker is a circuit breaker. It is safe for concurrent use.
type Breaker struct {
	name string
	cb   *gobreaker.CircuitBreaker[any]
}

// New returns a closed breaker named name, the name its logs and ErrOpen
// errors carry.
func New(name string, cfg Config, opts ...Option) (*Breaker, error) {
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("circuitbreaker %s: %w", name, err)
	}
	o := options{log: logger.Default()}
	for _, opt := range opts {
		opt(&o)
	}

	threshold := cfg.FailureThreshold
	settings := gobreaker.Settings{
		Name:        name,
		MaxRequests: cfg.HalfOpenRequests,
		Interval:    cfg.Interval,
		Timeout:     cfg.OpenTimeout,
		ReadyToTrip: func(c gobreaker.Counts) bool { return c.ConsecutiveFailures >= threshold },
		IsExcluded:  func(err error) bool { return o.isFailure == nil && errors.Is(err, context.Canceled) },
		OnStateChange: func(name string, from, to gobreaker.State) {
			o.log.Warn(context.Background(), "circuit breaker state changed",
				"breaker", name, "from", stateOf(from), "to", stateOf(to))
			if o.onStateChange != nil {
				o.onStateChange(name, stateOf(from), stateOf(to))
			}
		},
	}
	if o.isFailure != nil {
		isFailure := o.isFailure
		settings.IsSuccessful = func(err error) bool { return err == nil || !isFailure(err) }
	}
	return &Breaker{name: name, cb: gobreaker.NewCircuitBreaker[any](settings)}, nil
}

// Name returns the breaker name.
func (b *Breaker) Name() string { return b.name }

// State returns the current state.
func (b *Breaker) State() State { return stateOf(b.cb.State()) }

// Do runs fn unless the breaker is open, and records its result. It
// returns the error of fn, or an error wrapping ErrOpen without running
// fn. A panic in fn counts as a failure and is re-raised.
func (b *Breaker) Do(ctx context.Context, fn func(ctx context.Context) error) error {
	_, err := Execute(ctx, b, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, fn(ctx)
	})
	return err
}

// Execute is Do for a call that returns a value.
func Execute[T any](ctx context.Context, b *Breaker, fn func(ctx context.Context) (T, error)) (T, error) {
	v, err := b.cb.Execute(func() (any, error) { return fn(ctx) })
	if errors.Is(err, gobreaker.ErrOpenState) || errors.Is(err, gobreaker.ErrTooManyRequests) {
		var zero T
		return zero, fmt.Errorf("%w: %s", ErrOpen, b.name)
	}
	t, _ := v.(T) //nolint:errcheck // v is nil or a T
	return t, err //nolint:wrapcheck // the error of fn, unchanged
}
