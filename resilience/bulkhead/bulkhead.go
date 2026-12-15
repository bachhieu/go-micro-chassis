// Package bulkhead caps the number of concurrent calls to a dependency, so
// that a slow dependency holds at most that many goroutines and
// connections, and the rest of the service keeps working.
//
//	bh, _ := bulkhead.New("reports-db", bulkhead.Config{MaxConcurrent: 10, MaxWait: 100 * time.Millisecond})
//	err := bh.Do(ctx, func(ctx context.Context) error { return runReport(ctx) })
//	if errors.Is(err, bulkhead.ErrFull) { ... } // shed the load, e.g. answer 503
//
// A call that finds no free slot waits at most MaxWait, then fails with
// ErrFull: under overload the bulkhead sheds work instead of queueing it
// without bound.
package bulkhead

import (
	"context"
	"errors"
	"fmt"
	"time"

	"golang.org/x/sync/semaphore"
)

// ErrFull means no slot freed up within MaxWait.
var ErrFull = errors.New("bulkhead: full")

// Config configures a bulkhead.
type Config struct {
	// MaxConcurrent is the number of calls allowed to run at once.
	MaxConcurrent int `koanf:"max_concurrent"`
	// MaxWait is how long a call waits for a free slot; 0 fails at once.
	MaxWait time.Duration `koanf:"max_wait"`
}

// Validate reports a config that cannot run.
func (c Config) Validate() error {
	var errs []error
	if c.MaxConcurrent < 1 {
		errs = append(errs, errors.New("max_concurrent must be >= 1"))
	}
	if c.MaxWait < 0 {
		errs = append(errs, errors.New("max_wait must be >= 0"))
	}
	return errors.Join(errs...)
}

// Bulkhead limits concurrent calls. It is safe for concurrent use.
type Bulkhead struct {
	name    string
	sem     *semaphore.Weighted
	maxWait time.Duration
}

// New returns a bulkhead named name, the name its ErrFull errors carry.
func New(name string, cfg Config) (*Bulkhead, error) {
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("bulkhead %s: %w", name, err)
	}
	return &Bulkhead{name: name, sem: semaphore.NewWeighted(int64(cfg.MaxConcurrent)), maxWait: cfg.MaxWait}, nil
}

// Do runs fn once a slot is free and returns its error. It returns an
// error wrapping ErrFull if no slot freed up within MaxWait, or the cause
// of ctx if ctx ended first; fn does not run then.
func (b *Bulkhead) Do(ctx context.Context, fn func(ctx context.Context) error) error {
	if err := b.acquire(ctx); err != nil {
		return err
	}
	defer b.sem.Release(1)
	return fn(ctx)
}

func (b *Bulkhead) acquire(ctx context.Context) error {
	if b.sem.TryAcquire(1) {
		return nil
	}
	if b.maxWait == 0 {
		return fmt.Errorf("%w: %s", ErrFull, b.name)
	}
	wctx, cancel := context.WithTimeout(ctx, b.maxWait)
	defer cancel()
	if err := b.sem.Acquire(wctx, 1); err != nil {
		if cause := context.Cause(ctx); cause != nil {
			return fmt.Errorf("bulkhead %s: %w", b.name, cause)
		}
		return fmt.Errorf("%w: %s", ErrFull, b.name)
	}
	return nil
}
