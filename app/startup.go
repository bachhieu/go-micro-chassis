package app

import (
	"context"
	"errors"
	"time"

	"github.com/bachhieu/go-micro-chassis/app/apperr"
)

// startup validates, initializes and starts the modules. It returns the
// failure of a required module, or nil when every required module started or
// when shutdown was requested meanwhile.
func (a *App) startup(ctx context.Context, runs []*moduleRun, exits chan<- *moduleRun) *apperr.Error {
	for _, r := range runs {
		v, ok := r.m.(Validator)
		if !ok {
			continue
		}
		begin := time.Now()
		err := a.callWithTimeout(ctx, r, apperr.PhaseValidate, apperr.CodeValidateFailed, v.Validate)
		r.startupTook += time.Since(begin)
		if failure := a.handleStartupError(ctx, r, err); failure != nil || interrupted(err) {
			return failure
		}
	}

	for _, r := range runs {
		if r.skipped {
			continue
		}
		begin := time.Now()
		err := a.callWithTimeout(ctx, r, apperr.PhaseInit, apperr.CodeInitFailed, r.m.Init)
		r.startupTook += time.Since(begin)
		if err == nil {
			r.initialized = true
			a.setModuleState(r, moduleInitialized)
			continue
		}
		if failure := a.handleStartupError(ctx, r, err); failure != nil || interrupted(err) {
			return failure
		}
		r.retryInit = r.skipped && a.retry.enabled()
	}

	// Two servers on one port: fail before anything binds. An optional
	// module is skipped instead; it was initialized, so Stop still runs.
	for {
		r, err := checkAddrs(runs)
		if err == nil {
			break
		}
		if failure := a.handleStartupError(ctx, r, err); failure != nil {
			return failure
		}
	}

	a.setState(StateStarting)
	for _, r := range runs {
		if r.skipped {
			continue
		}
		begin := time.Now()
		err := a.start(ctx, r, exits)
		r.startupTook += time.Since(begin)
		if err == nil {
			a.setModuleState(r, moduleRunning)
			a.log.Info(ctx, "module ready", "module", r.name, "took", r.startupTook.Round(time.Microsecond))
			continue
		}
		if interrupted(err) {
			return nil
		}
		a.setModuleState(r, moduleFailed)
		if r.optional && !errors.Is(err.Cause, errStartupDeadline) {
			a.markDegraded(ctx, r, err) // stays initialized: Stop is still called
			continue
		}
		a.logFailure(ctx, err)
		return err
	}
	return nil
}

// handleStartupError deals with a Validate or Init error. It returns the
// error if the module is required, and marks optional modules as skipped.
func (a *App) handleStartupError(ctx context.Context, r *moduleRun, err *apperr.Error) *apperr.Error {
	switch {
	case err == nil:
		return nil
	case interrupted(err):
		return nil
	case r.optional && !errors.Is(err.Cause, errStartupDeadline):
		r.skipped = true
		a.setModuleState(r, moduleFailed)
		a.markDegraded(ctx, r, err)
		return nil
	default:
		a.setModuleState(r, moduleFailed)
		a.logFailure(ctx, err)
		return err
	}
}

// callWithTimeout runs fn with the startup timeout and recovers panics. A
// module that ignores ctx and hangs is abandoned once the timeout passes.
func (a *App) callWithTimeout(ctx context.Context, r *moduleRun, phase apperr.Phase, code apperr.Code, fn func(context.Context) error) *apperr.Error {
	cctx, cancel := context.WithTimeout(ctx, a.startupTimeout)
	defer cancel()

	done := make(chan *apperr.Error, 1)
	go func() { done <- a.safeCall(r, phase, code, func() error { return fn(cctx) }) }()

	select {
	case err := <-done:
		if err != nil && ctx.Err() != nil {
			return aborted(ctx, r, phase, code)
		}
		return err
	case <-cctx.Done():
		if ctx.Err() != nil {
			return aborted(ctx, r, phase, code)
		}
		return &apperr.Error{Module: r.name, Phase: phase, Code: apperr.CodeTimeout, Cause: apperr.ErrStartupTimeout}
	}
}

// start launches Start in its own goroutine and waits until the module is
// ready, Start returns, the startup timeout passes or shutdown is requested.
func (a *App) start(ctx context.Context, r *moduleRun, exits chan<- *moduleRun) *apperr.Error {
	r.started = true
	ready := func() { r.readyOnce.Do(func() { close(r.readyCh) }) }
	go func() {
		r.startErr = a.safeCall(r, apperr.PhaseStart, apperr.CodeStartFailed, func() error { return r.m.Start(r.ctx, ready) })
		close(r.startDone)
		exits <- r
	}()

	timer := time.NewTimer(a.startupTimeout)
	defer timer.Stop()

	select {
	case <-r.readyCh:
		return nil
	case <-r.startDone:
		r.handled = true
		if r.startErr == nil {
			r.passive = true
			return nil
		}
		return r.startErr
	case <-timer.C:
		r.cancel()
		r.handled = true // the error Start returns after this is expected
		return &apperr.Error{Module: r.name, Phase: apperr.PhaseStart, Code: apperr.CodeTimeout, Cause: apperr.ErrStartupTimeout}
	case <-ctx.Done():
		r.cancel() // abort the start; Stop is still called
		r.handled = true
		return aborted(ctx, r, apperr.PhaseStart, apperr.CodeStartFailed)
	}
}

// aborted is the error of a startup step cut short because the startup ctx
// is done: the whole-startup deadline passed, or shutdown was requested.
func aborted(ctx context.Context, r *moduleRun, phase apperr.Phase, code apperr.Code) *apperr.Error {
	if errors.Is(context.Cause(ctx), errStartupDeadline) {
		return &apperr.Error{Module: r.name, Phase: phase, Code: apperr.CodeTimeout, Cause: errStartupDeadline}
	}
	return &apperr.Error{Module: r.name, Phase: phase, Code: code, Cause: errInterrupted}
}
