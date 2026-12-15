// Package health holds the health model of an app (Status, Result, Report,
// Aggregate), the Prober interface the transport probes ask, and the
// Checker that runs health checks in parallel with a timeout and a cache.
// Results never carry the check error: it is logged, not exposed by the
// probe endpoints.
package health

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/bachhieu/go-micro-chassis/logger"
)

// Status is the health of the app or of one check.
type Status string

// Statuses, from the app lifecycle and the checks.
const (
	// StatusStarting means startup is not finished.
	StatusStarting Status = "starting"
	// StatusHealthy means every check passes.
	StatusHealthy Status = "healthy"
	// StatusDegraded means only optional checks fail: the service still
	// takes traffic.
	StatusDegraded Status = "degraded"
	// StatusUnhealthy means a required check fails: the service takes no
	// traffic.
	StatusUnhealthy Status = "unhealthy"
	// StatusDraining means the service is shutting down.
	StatusDraining Status = "draining"
)

// Ready reports whether a service with status s takes traffic: healthy or
// degraded.
func (s Status) Ready() bool {
	return s == StatusHealthy || s == StatusDegraded
}

// Result is the outcome of one health check. Err is for logs only and is not
// encoded to JSON.
type Result struct {
	Name     string        `json:"name"`
	Status   Status        `json:"status"`
	Optional bool          `json:"optional,omitempty"`
	Duration time.Duration `json:"-"`
	Err      error         `json:"-"`
}

// Report is the health of the app: its status and the result of
// each check. It encodes to JSON as {"status": "...", "checks": [...]}.
type Report struct {
	Status Status   `json:"status"`
	Checks []Result `json:"checks"`
}

// Ready reports whether the service takes traffic.
func (r Report) Ready() bool { return r.Status.Ready() }

// Aggregate returns the report of results: unhealthy if a required check
// fails, degraded if only optional checks fail, healthy otherwise.
func Aggregate(results []Result) Report {
	st := StatusHealthy
	for _, r := range results {
		if r.Status == StatusHealthy {
			continue
		}
		if !r.Optional {
			st = StatusUnhealthy
			break
		}
		st = StatusDegraded
	}
	if results == nil {
		results = []Result{}
	}
	return Report{Status: st, Checks: results}
}

// Prober is what the probe endpoints of a transport ask; *app.App is one.
type Prober interface {
	// Live reports whether the process is alive (liveness probe).
	Live() bool
	// Started reports whether startup has finished (startup probe).
	Started() bool
	// Health returns the current report (readiness probe).
	Health(ctx context.Context) Report
}

type check struct {
	name     string
	optional bool
	fn       func(ctx context.Context) error
}

// Checker runs health checks in parallel with a timeout and caches the
// results for a short time, so frequent probes do not hammer a database.
// Add checks before the first Run.
type Checker struct {
	timeout time.Duration
	ttl     time.Duration
	log     logger.Logger
	now     func() time.Time

	mu      sync.Mutex
	checks  []check
	cached  []Result
	expires time.Time
	running chan struct{} // closed when the run in progress ends
}

// Default check settings.
const (
	// DefaultTimeout is how long each check may take.
	DefaultTimeout = 2 * time.Second
	// DefaultCacheTTL is how long results are reused.
	DefaultCacheTTL = 3 * time.Second
)

// NewChecker returns a Checker without checks. Each check may take timeout
// (DefaultTimeout if not positive); results are reused for ttl (0 disables
// the cache). A nil log means logger.Default().
func NewChecker(timeout, ttl time.Duration, log logger.Logger) *Checker {
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	if log == nil {
		log = logger.Default()
	}
	return &Checker{timeout: timeout, ttl: max(ttl, 0), log: log, now: time.Now}
}

// Add registers a check. An optional check that fails degrades the app; a
// required one makes it unhealthy.
func (c *Checker) Add(name string, optional bool, fn func(context.Context) error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.checks = append(c.checks, check{name: name, optional: optional, fn: fn})
	c.expires = time.Time{}
}

// Run returns the result of every check, in the order they were added. It
// reuses results younger than the cache TTL, and concurrent calls share one
// run.
func (c *Checker) Run(ctx context.Context) []Result {
	for {
		c.mu.Lock()
		if c.cached != nil && c.now().Before(c.expires) {
			out := c.cached
			c.mu.Unlock()
			return out
		}
		if wait := c.running; wait != nil {
			c.mu.Unlock()
			select {
			case <-wait:
				continue
			case <-ctx.Done():
				return c.timedOut()
			}
		}
		done := make(chan struct{})
		c.running = done
		checks := c.checks
		c.mu.Unlock()

		results := c.runAll(context.WithoutCancel(ctx), checks)

		c.mu.Lock()
		c.cached = results
		c.expires = c.now().Add(c.ttl)
		c.running = nil
		c.mu.Unlock()
		close(done)
		return results
	}
}

// timedOut is the result when the caller stops waiting for a shared run.
func (c *Checker) timedOut() []Result {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]Result, len(c.checks))
	for i, ch := range c.checks {
		out[i] = Result{Name: ch.name, Status: StatusUnhealthy, Optional: ch.optional, Err: context.DeadlineExceeded}
	}
	return out
}

func (c *Checker) runAll(ctx context.Context, checks []check) []Result {
	results := make([]Result, len(checks))
	var wg sync.WaitGroup
	for i, ch := range checks {
		wg.Go(func() { results[i] = c.runOne(ctx, ch) })
	}
	wg.Wait()
	return results
}

// runOne runs one check with the timeout. A check that ignores ctx is
// abandoned when the timeout passes; a panic counts as a failure.
func (c *Checker) runOne(ctx context.Context, ch check) Result {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	begin := time.Now()

	errCh := make(chan error, 1)
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				errCh <- fmt.Errorf("health check panic: %v", rec)
			}
		}()
		errCh <- ch.fn(ctx)
	}()

	var err error
	select {
	case err = <-errCh:
	case <-ctx.Done():
		err = fmt.Errorf("health check: %w", ctx.Err())
	}
	r := Result{Name: ch.name, Status: StatusHealthy, Optional: ch.optional, Duration: time.Since(begin)}
	if err != nil {
		r.Status, r.Err = StatusUnhealthy, err
		if errors.Is(err, context.DeadlineExceeded) {
			err = fmt.Errorf("timed out after %s: %w", c.timeout, err)
		}
		c.log.Warn(ctx, "health check failed", "check", ch.name, "optional", ch.optional, "err", err)
	}
	return r
}
