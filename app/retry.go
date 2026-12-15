package app

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/bachhieu/go-micro-chassis/app/apperr"
)

// Default backoff of the Init retries of optional modules.
const (
	DefaultRetryInitial = time.Second
	DefaultRetryMax     = 30 * time.Second
)

// RetryConfig is app.optional_retry: how an optional module whose Init
// failed is retried while the app runs.
//
//	app:
//	  optional_retry:
//	    enabled: true   # default true
//	    initial: 1s     # first wait, doubled after each failure
//	    max: 30s        # longest wait
//
// Keys left out keep the value set in code (WithOptionalRetry,
// WithoutOptionalRetry), else the default.
type RetryConfig struct {
	// Enabled turns the retries on or off; nil keeps the code's choice.
	Enabled *bool `koanf:"enabled"`
	// Initial is the wait before the first retry.
	Initial time.Duration `koanf:"initial" validate:"gte=0"`
	// Max caps the wait between two retries.
	Max time.Duration `koanf:"max" validate:"gte=0"`
}

// merge returns r with the fields set in over replacing its own.
func (r RetryConfig) merge(over RetryConfig) RetryConfig {
	if over.Enabled != nil {
		r.Enabled = over.Enabled
	}
	if over.Initial > 0 {
		r.Initial = over.Initial
	}
	if over.Max > 0 {
		r.Max = over.Max
	}
	return r
}

func (r RetryConfig) enabled() bool { return r.Enabled == nil || *r.Enabled }

// WithOptionalRetry sets the backoff of the Init retries of optional
// modules: wait initial, then double the wait after each failure, up to
// max. Non-positive values keep the defaults (1s, 30s). The app.optional_retry
// config section wins over it.
func WithOptionalRetry(initial, maxWait time.Duration) Option {
	return func(a *App) {
		on := true
		a.retry.Enabled = &on
		if initial > 0 {
			a.retry.Initial = initial
		}
		if maxWait > 0 {
			a.retry.Max = maxWait
		}
	}
}

// WithoutOptionalRetry leaves an optional module whose Init failed degraded
// until the process restarts. app.optional_retry.enabled wins over it.
func WithoutOptionalRetry() Option {
	return func(a *App) {
		off := false
		a.retry.Enabled = &off
	}
}

// retrier retries Init of the optional modules that failed it, each in its
// own goroutine, until Init succeeds or the app stops. A goroutine only
// calls Init: the Run goroutine starts the module once it is reported on
// recovered, so the moduleRun is never written by two goroutines.
type retrier struct {
	app       *App
	cfg       RetryConfig
	ctx       context.Context
	cancel    context.CancelFunc
	wg        sync.WaitGroup
	recovered chan *moduleRun
	waiting   []*moduleRun
}

func newRetrier(base context.Context, a *App, runs []*moduleRun, cfg RetryConfig) *retrier {
	ctx, cancel := context.WithCancel(base)
	rt := &retrier{app: a, cfg: cfg, ctx: ctx, cancel: cancel}
	for _, r := range runs {
		if r.retryInit {
			rt.waiting = append(rt.waiting, r)
		}
	}
	// Buffered: a goroutine never blocks on a Run goroutine that stopped.
	rt.recovered = make(chan *moduleRun, len(rt.waiting))
	return rt
}

// start launches one goroutine per module to retry.
func (rt *retrier) start() {
	for _, r := range rt.waiting {
		rt.wg.Add(1)
		go rt.loop(r)
	}
}

func (rt *retrier) loop(r *moduleRun) {
	defer rt.wg.Done()
	wait := rt.cfg.Initial
	for attempt := 1; ; attempt++ {
		timer := time.NewTimer(wait)
		select {
		case <-rt.ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		err := rt.app.callWithTimeout(rt.ctx, r, apperr.PhaseInit, apperr.CodeInitFailed, r.m.Init)
		if err == nil {
			rt.recovered <- r
			return
		}
		if rt.ctx.Err() != nil {
			return
		}
		wait = min(wait*2, rt.cfg.Max)
		rt.app.log.Warn(rt.ctx, "optional module init retry failed", "module", r.name, "attempt", attempt, "next_in", wait, "err", err)
	}
}

// stop cancels the retries and waits for the goroutines. It returns the
// modules whose Init succeeded but that were not started: they must still
// be stopped.
func (rt *retrier) stop() []*moduleRun {
	rt.cancel()
	rt.wg.Wait()
	var initialized []*moduleRun
	for {
		select {
		case r := <-rt.recovered:
			initialized = append(initialized, r)
		default:
			return initialized
		}
	}
}

// recoverModule starts a module whose Init retry succeeded and, once it is
// ready, takes it out of the degraded list and adds its health check. A
// Start failure leaves it degraded; Stop is still called. It runs in the
// Run goroutine.
func (a *App) recoverModule(ctx context.Context, r *moduleRun, exits chan<- *moduleRun) {
	r.initialized, r.skipped = true, false
	a.setModuleState(r, moduleInitialized)
	if err := a.start(ctx, r, exits); err != nil {
		if !interrupted(err) {
			a.setModuleState(r, moduleFailed)
			a.log.Warn(ctx, "optional module started after retry failed, app degraded", "err", err)
		}
		return
	}
	a.setModuleState(r, moduleRunning)
	a.mu.Lock()
	a.degraded = slices.DeleteFunc(a.degraded, func(name string) bool { return name == r.name })
	checker := a.checker
	a.mu.Unlock()
	if hc, ok := r.m.(HealthChecker); ok && checker != nil {
		checker.Add(r.name, r.optional, hc.Check)
	}
	a.log.Info(ctx, "optional module recovered", "module", r.name)
}
