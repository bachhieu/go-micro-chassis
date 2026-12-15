// Package ratelimit limits how often something happens with a token
// bucket: Rate tokens are added per second up to Burst, and each event
// takes one.
//
// Limiter is one bucket, e.g. for the calls to a rate-limited API. Keyed
// keeps one bucket per key, such as a client IP or a user ID, and forgets
// the keys that stay idle:
//
//	perIP, _ := ratelimit.NewKeyed(ratelimit.Config{Rate: 10, Burst: 20}, 10*time.Minute)
//	if !perIP.Allow(clientIP) {
//		// answer 429
//	}
//
// Both are local to the process: N replicas allow N times the rate. A
// limit shared by every replica needs a distributed limiter, such as one
// backed by Redis.
package ratelimit

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// ErrLimited means Wait could not get a token before the deadline of its
// context.
var ErrLimited = errors.New("ratelimit: limited")

// Config configures a token bucket.
type Config struct {
	// Rate is the number of events allowed per second on average.
	Rate float64 `koanf:"rate"`
	// Burst is the number of events allowed at once.
	Burst int `koanf:"burst"`
}

// Validate reports a config that cannot run.
func (c Config) Validate() error {
	var errs []error
	if c.Rate <= 0 {
		errs = append(errs, errors.New("rate must be > 0"))
	}
	if c.Burst < 1 {
		errs = append(errs, errors.New("burst must be >= 1"))
	}
	return errors.Join(errs...)
}

// Limiter is a token bucket. It is safe for concurrent use.
type Limiter struct {
	l *rate.Limiter
}

// New returns a full bucket.
func New(cfg Config) (*Limiter, error) {
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("ratelimit: %w", err)
	}
	return &Limiter{l: rate.NewLimiter(rate.Limit(cfg.Rate), cfg.Burst)}, nil
}

// Allow takes a token if one is available and reports whether it did. It
// never waits.
func (l *Limiter) Allow() bool { return l.l.Allow() }

// Wait blocks until a token is available. It returns an error wrapping
// ErrLimited at once if the token would come after the deadline of ctx,
// and the cause of ctx if ctx ends while waiting.
func (l *Limiter) Wait(ctx context.Context) error {
	if err := l.l.Wait(ctx); err != nil {
		if cause := context.Cause(ctx); cause != nil {
			return fmt.Errorf("ratelimit: %w", cause)
		}
		return fmt.Errorf("%w: %w", ErrLimited, err)
	}
	return nil
}

type entry struct {
	l    *rate.Limiter
	seen time.Time
}

// Keyed keeps one token bucket per key. A key unused for idleTTL is
// forgotten, so its next event finds a full bucket. It is safe for
// concurrent use.
type Keyed struct {
	cfg     Config
	idleTTL time.Duration
	now     func() time.Time

	mu        sync.Mutex
	entries   map[string]*entry
	lastSweep time.Time
}

// NewKeyed returns an empty set of buckets. idleTTL must be longer than the
// time a bucket takes to refill (Burst/Rate seconds), or a key could get a
// full bucket back sooner than the rate allows.
func NewKeyed(cfg Config, idleTTL time.Duration) (*Keyed, error) {
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("ratelimit: %w", err)
	}
	refill := time.Duration(float64(cfg.Burst) / cfg.Rate * float64(time.Second))
	if idleTTL < refill {
		return nil, fmt.Errorf("ratelimit: idle TTL %s is shorter than the refill time %s", idleTTL, refill)
	}
	return &Keyed{cfg: cfg, idleTTL: idleTTL, now: time.Now, entries: make(map[string]*entry)}, nil
}

// Allow takes a token from the bucket of key if one is available and
// reports whether it did.
func (k *Keyed) Allow(key string) bool {
	now := k.now()
	k.mu.Lock()
	defer k.mu.Unlock()
	k.sweep(now)
	e, ok := k.entries[key]
	if !ok {
		e = &entry{l: rate.NewLimiter(rate.Limit(k.cfg.Rate), k.cfg.Burst)}
		k.entries[key] = e
	}
	e.seen = now
	return e.l.AllowN(now, 1)
}

// Len returns the number of keys held.
func (k *Keyed) Len() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return len(k.entries)
}

// sweep forgets the idle keys, at most once per idleTTL so that Allow
// stays O(1) on average.
func (k *Keyed) sweep(now time.Time) {
	if now.Sub(k.lastSweep) < k.idleTTL {
		return
	}
	k.lastSweep = now
	for key, e := range k.entries {
		if now.Sub(e.seen) >= k.idleTTL {
			delete(k.entries, key)
		}
	}
}
