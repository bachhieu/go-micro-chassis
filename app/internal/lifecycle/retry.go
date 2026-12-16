package lifecycle

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/bachhieu/go-micro-chassis/app/apperr"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// retryOptional retries Init of the optional modules that failed it, each in
// its own goroutine, and sends those that recover. The goroutines only call
// Init: Wait starts the module, so it is never written by two goroutines.
func (l *Lifecycle) retryOptional(ctx context.Context) (recovered chan *module, stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	recovered = make(chan *module, len(l.modules)) // buffered: Wait may have returned
	var wg sync.WaitGroup
	for _, m := range l.modules {
		if !m.retryInit {
			continue
		}
		wg.Go(func() {
			if l.retryInit(ctx, m) {
				recovered <- m
			}
		})
	}
	return recovered, func() {
		cancel()
		wg.Wait()
		close(recovered)
		for m := range recovered { // Init succeeded, never started: Stop must be called
			m.initialized = true
		}
	}
}

// retryInit calls Init until it succeeds. It returns false when ctx is done.
func (l *Lifecycle) retryInit(ctx context.Context, m *module) bool {
	retry := l.cfg.OptionalRetry
	wait := retry.Initial
	for attempt := 1; ; attempt++ {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(wait):
		}
		err := l.callWithTimeout(ctx, m, apperr.PhaseInit, apperr.CodeInitFailed, m.impl.Init)
		if err == nil {
			return true
		}
		if ctx.Err() != nil {
			return false
		}
		wait = min(wait*2, retry.Max)
		logger.Warn(ctx, "optional module init retry failed", "module", m.name, "attempt", attempt, "next_in", wait, "err", err)
	}
}

// recoverModule starts a module whose Init retry succeeded and, once it is
// ready, takes it out of the degraded list and adds its health check. A
// Start failure leaves it degraded; Stop is still called.
func (l *Lifecycle) recoverModule(ctx context.Context, m *module) {
	m.initialized = true
	l.setModuleState(m, moduleInitialized)
	if err := l.start(ctx, m); err != nil {
		if !interrupted(err) {
			l.setModuleState(m, moduleFailed)
			logger.Warn(ctx, "optional module started after retry failed, app degraded", "err", err)
		}
		return
	}
	l.setModuleState(m, moduleRunning)
	l.mu.Lock()
	l.degraded = slices.DeleteFunc(l.degraded, func(name string) bool { return name == m.name })
	l.mu.Unlock()
	l.addCheck(m)
	logger.Info(ctx, "optional module recovered", "module", m.name)
}
