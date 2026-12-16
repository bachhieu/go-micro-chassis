package app

import (
	"context"
	"slices"
	"time"

	"github.com/bachhieu/go-micro-chassis/app/health"
)

// Live reports whether the process is alive: true until Run has returned,
// including during shutdown, so Kubernetes does not kill the process while
// it drains. Use it for the liveness probe.
func (a *App) Live() bool {
	s := a.State()
	return s != StateStopped && s != StateFailed
}

// buildChecker collects the HealthChecker modules that started, once the app
// runs. Optional modules that failed are reported by Health as failing
// checks without being called.
func (a *App) buildChecker(runs []*moduleRun) *health.Checker {
	a.mu.Lock()
	degraded := slices.Clone(a.degraded)
	a.mu.Unlock()

	c := health.NewChecker(a.healthTimeout, a.healthTTL, a.log)
	for _, r := range runs {
		hc, ok := r.m.(HealthChecker)
		if !ok || r.skipped || slices.Contains(degraded, r.name) {
			continue
		}
		c.Add(r.name, r.optional, hc.Check)
	}
	return c
}

// Health returns the health of the app:
//
//   - starting until every module is ready, draining once shutdown begins,
//     unhealthy after Run returned;
//   - while running, the checks of the modules that implement HealthChecker
//     (run in parallel, 2s timeout, cached 3s by default) plus the optional
//     modules that failed: unhealthy if a required module fails, degraded
//     if only optional ones do.
//
// The report holds no error message, so probe endpoints can return it.
func (a *App) Health(ctx context.Context) health.Report {
	a.mu.Lock()
	state, checker, degraded, m := a.state, a.checker, slices.Clone(a.degraded), a.metrics
	a.mu.Unlock()

	switch state {
	case StateCreated, StateInitializing, StateStarting:
		return health.Report{Status: health.StatusStarting, Checks: []health.Result{}}
	case StateStopping:
		return health.Report{Status: health.StatusDraining, Checks: []health.Result{}}
	case StateRunning:
	default:
		return health.Report{Status: health.StatusUnhealthy, Checks: []health.Result{}}
	}

	var results []health.Result
	if checker != nil {
		results = slices.Clone(checker.Run(ctx))
	}
	for _, name := range degraded {
		results = append(results, health.Result{Name: name, Status: health.StatusUnhealthy, Optional: true})
	}
	m.recordHealth(ctx, results)
	return health.Aggregate(results)
}

// Ready reports whether the app takes traffic: it is running and no
// required module is unhealthy (see Health). It is false as soon as
// shutdown starts. Use it for the readiness probe.
func (a *App) Ready() bool {
	if a.State() != StateRunning {
		return false
	}
	return a.Health(context.Background()).Ready()
}

// Started reports whether startup has finished: every module became ready
// once. It stays true afterwards. Use it for the startup probe.
func (a *App) Started() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.started
}

var _ health.Prober = (*App)(nil)

// Default health check settings, see WithHealthTimeout and
// WithHealthCacheTTL.
const (
	DefaultHealthTimeout  = health.DefaultTimeout
	DefaultHealthCacheTTL = health.DefaultCacheTTL
)

// WithHealthTimeout sets how long each module health check may take.
// Non-positive values are ignored.
func WithHealthTimeout(d time.Duration) Option {
	return func(a *App) {
		if d > 0 {
			a.healthTimeout = d
		}
	}
}

// WithHealthCacheTTL sets how long health results are reused. 0 disables
// the cache; negative values are ignored.
func WithHealthCacheTTL(d time.Duration) Option {
	return func(a *App) {
		if d >= 0 {
			a.healthTTL = d
		}
	}
}
