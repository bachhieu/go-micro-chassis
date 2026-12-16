package app

import (
	"context"
	"fmt"
	"time"

	"github.com/bachhieu/go-micro-chassis/app/apperr"
)

// Shutdown asks a running app to stop and waits until it has stopped, or
// until ctx is done. It returns the same result as Run. Calling it again
// waits for the same shutdown. It returns ErrNotRunning if Run has not been
// called.
//
// The modules get the app's shutdown timeout, not ctx: ctx only bounds how
// long this call waits.
func (a *App) Shutdown(ctx context.Context) error {
	a.mu.Lock()
	if a.state == StateCreated {
		a.mu.Unlock()
		return apperr.ErrNotRunning
	}
	a.mu.Unlock()

	a.requestShutdown()
	select {
	case <-a.done:
		return a.err
	case <-ctx.Done():
		return fmt.Errorf("chassis: waiting for shutdown: %w", ctx.Err())
	}
}

func (a *App) requestShutdown() {
	a.shutdownOnce.Do(func() {
		close(a.shutdownCh)
		a.mu.Lock()
		cancel, cancelRetry := a.cancelStartup, a.cancelRetry
		a.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		if cancelRetry != nil {
			cancelRetry()
		}
	})
}

// stopAll stops every initialized module in reverse order within the
// shutdown timeout and returns the failures of required modules.
func (a *App) stopAll(base context.Context, runs []*moduleRun) []*apperr.Error {
	ctx, cancel := context.WithTimeout(base, a.shutdownTimeout)
	defer cancel()

	var errs []*apperr.Error
	for i := len(runs) - 1; i >= 0; i-- {
		r := runs[i]
		if !r.initialized {
			r.cancel()
			continue
		}
		// A module that failed stays failed; Stop still releases what it holds.
		failed := r.state == moduleFailed
		if !failed {
			a.setModuleState(r, moduleStopping)
		}
		begin := time.Now()
		err := a.stop(ctx, r)
		took := time.Since(begin)
		r.cancel()
		a.mu.Lock()
		m := a.metrics
		a.mu.Unlock()
		m.recordShutdown(ctx, r.name, took)
		if err == nil {
			if !failed {
				a.setModuleState(r, moduleStopped)
			}
			a.log.Info(ctx, "module stopped", "module", r.name, "took", took.Round(time.Microsecond))
			continue
		}
		a.setModuleState(r, moduleFailed)
		if r.optional {
			a.log.Warn(ctx, "optional module failed to stop", "err", err)
			continue
		}
		a.logFailure(ctx, err)
		errs = append(errs, err)
	}
	return errs
}

// stop calls Stop and waits for both Stop and Start to return. When the
// deadline passes (or has already passed because earlier modules used the
// budget) it cancels the module's context and waits stopGrace more; only a
// module that is still not done after that is reported as a timeout.
func (a *App) stop(ctx context.Context, r *moduleRun) *apperr.Error {
	stopDone := make(chan *apperr.Error, 1)
	go func() {
		stopDone <- a.safeCall(r, apperr.PhaseStop, apperr.CodeStopFailed, func() error { return r.m.Stop(ctx) })
	}()

	var startDone <-chan struct{}
	if r.started {
		startDone = r.startDone
	}
	var stopErr *apperr.Error
	stopReturned := false

	waitBoth := func(deadline <-chan struct{}) bool {
		for !stopReturned || startDone != nil {
			select {
			case stopErr = <-stopDone:
				stopReturned = true
			case <-startDone:
				startDone = nil
			case <-deadline:
				return false
			}
		}
		return true
	}

	if !waitBoth(ctx.Done()) {
		r.cancel()
		grace, cancel := context.WithTimeout(context.Background(), stopGrace)
		defer cancel()
		if !waitBoth(grace.Done()) {
			return &apperr.Error{Module: r.name, Phase: apperr.PhaseStop, Code: apperr.CodeTimeout, Cause: apperr.ErrShutdownTimeout}
		}
		a.log.Warn(ctx, "module stopped after the shutdown deadline", "module", r.name)
	}
	if stopErr != nil {
		return stopErr
	}
	// Start returned an error while stopping (e.g. a server that failed to
	// drain); report it unless it was already handled.
	if r.started && !r.handled && r.startErr != nil {
		r.handled = true
		return &apperr.Error{Module: r.name, Phase: apperr.PhaseStop, Code: apperr.CodeStopFailed, Cause: r.startErr.Cause, Stack: r.startErr.Stack}
	}
	return nil
}
