package app

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	"github.com/bachhieu/go-micro-chassis/app/apperr"
	"github.com/bachhieu/go-micro-chassis/app/buildinfo"
	"github.com/bachhieu/go-micro-chassis/app/internal/banner"
	"github.com/bachhieu/go-micro-chassis/app/internal/registry"
)

var (
	// errInterrupted marks a startup step aborted because shutdown was
	// requested.
	errInterrupted = errors.New("startup interrupted")
	// errExitedUnexpectedly is the cause when Start returns nil after ready
	// while the app is still running.
	errExitedUnexpectedly = errors.New("exited unexpectedly")
	// errStartupDeadline is the cause when the whole startup took longer
	// than WithTotalStartupTimeout.
	errStartupDeadline = fmt.Errorf("%w: app startup deadline passed", apperr.ErrStartupTimeout)
)

func interrupted(err *apperr.Error) bool {
	return err != nil && errors.Is(err.Cause, errInterrupted)
}

// Run starts every module and blocks until the app has stopped. The app
// stops when ctx is cancelled (e.g. by signal.NotifyContext), when Shutdown
// is called, or when a required module fails.
//
// Run returns nil after a clean shutdown, ErrAlreadyRunning if called more
// than once, and otherwise a *AggregateError with every module failure.
// Modules get contexts that keep the values of ctx, plus the instance
// app config (ConfigFromContext), but are not cancelled with it; stopping
// happens through Stop.
func (a *App) Run(ctx context.Context) (err error) {
	a.mu.Lock()
	if a.state != StateCreated {
		a.mu.Unlock()
		return apperr.ErrAlreadyRunning
	}
	a.state = StateInitializing
	begin := time.Now()
	ctx = ContextWithConfig(ctx, a.cfg)
	startupCtx, cancelStartup := context.WithCancel(ctx)
	if a.totalStartup > 0 {
		var cancelDeadline context.CancelFunc
		startupCtx, cancelDeadline = context.WithTimeoutCause(startupCtx, a.totalStartup, errStartupDeadline)
		defer cancelDeadline()
	}
	a.cancelStartup = cancelStartup
	a.mu.Unlock()

	defer func() {
		cancelStartup()
		a.mu.Lock()
		a.state = StateStopped
		if err != nil {
			a.state = StateFailed
		}
		a.err = err
		a.mu.Unlock()
		a.closeLogFile()
		close(a.done)
	}()
	if a.cfgErr != nil {
		e := &apperr.Error{Phase: apperr.PhaseValidate, Code: apperr.CodeValidateFailed, Cause: a.cfgErr}
		a.logFailure(ctx, e)
		return &apperr.AggregateError{Errors: []*apperr.Error{e}}
	}
	select {
	case <-a.shutdownCh: // Shutdown raced with Run before cancelStartup was set
		cancelStartup()
	default:
	}

	a.reg.Seal()
	base := context.WithoutCancel(ctx)
	runs := a.newRuns(base)
	exits := make(chan *moduleRun, len(runs))

	a.log.Info(ctx, "app starting", "app", a.cfg, "build", buildinfo.Read(), "modules", moduleNames(runs))

	failure := a.startup(startupCtx, runs, exits)

	var errs []*apperr.Error
	if failure == nil && startupCtx.Err() == nil {
		// After Init, so a metrics SDK installed by a module (observability)
		// is the provider used.
		if unregister, err := a.registerMetrics(ctx, runs); err != nil {
			a.log.Warn(ctx, "app metrics disabled", "err", err)
		} else {
			defer unregister()
		}
		checker := a.buildChecker(runs)
		// Cancelled by Shutdown too: it aborts the Init retries and the start
		// of a module they recovered.
		runCtx, cancelRun := context.WithCancel(ctx)
		defer cancelRun()
		rt := newRetrier(runCtx, a, runs, a.retry)
		a.mu.Lock()
		a.checker, a.started, a.state, a.cancelRetry = checker, true, StateRunning, cancelRun
		a.mu.Unlock()
		close(a.running)
		a.log.Info(ctx, "app running", "started_in", time.Since(begin).Round(time.Millisecond))
		a.printBanner(runs, time.Since(begin))
		rt.start()
		runtimeErr := a.wait(runCtx, exits, rt)
		// Initialized by a retry but not started: Stop is still called.
		for _, r := range rt.stop() {
			r.initialized, r.skipped = true, false
		}
		if runtimeErr != nil {
			errs = append(errs, runtimeErr)
		}
	}

	a.setState(StateStopping)
	a.log.Info(ctx, "app stopping")
	stopErrs := a.stopAll(base, runs)

	if failure != nil {
		for _, e := range stopErrs {
			failure.Rollback = append(failure.Rollback, e)
		}
		errs = append(errs, failure)
	} else {
		errs = append(errs, stopErrs...)
	}

	if len(errs) > 0 {
		a.log.Error(ctx, "app stopped with errors", "errors", len(errs))
		return &apperr.AggregateError{Errors: errs}
	}
	a.log.Info(ctx, "app stopped")
	return nil
}

func (a *App) setState(s State) {
	a.mu.Lock()
	a.state = s
	a.mu.Unlock()
}

// moduleRun is the runtime state of one module. Only the Run goroutine reads
// or writes it, except startErr, which the Start goroutine writes before
// closing startDone.
type moduleRun struct {
	m        Module
	name     string
	optional bool

	state       moduleState   // written by the Run goroutine under App.mu
	startupTook time.Duration // Validate + Init + Start until ready

	// ctx is cancelled only to abort the module hard (timeouts).
	ctx    context.Context
	cancel context.CancelFunc

	skipped     bool // failed Validate or Init: never started or stopped
	initialized bool // Init succeeded: Stop must be called
	retryInit   bool // optional, Init failed: retried while the app runs

	started   bool
	startDone chan struct{}
	startErr  *apperr.Error
	readyCh   chan struct{}
	readyOnce sync.Once

	handled bool // Start's return has been dealt with
	passive bool // Start returned nil before ready: no background work
}

func (a *App) newRuns(base context.Context) []*moduleRun {
	entries := a.reg.Entries()
	runs := make([]*moduleRun, len(entries))
	for i, e := range entries {
		ctx, cancel := context.WithCancel(base)
		runs[i] = &moduleRun{
			m:         e.Module,
			name:      e.Module.Name(),
			optional:  e.Criticality == registry.Optional,
			state:     moduleCreated,
			ctx:       ctx,
			cancel:    cancel,
			startDone: make(chan struct{}),
			readyCh:   make(chan struct{}),
		}
	}
	return runs
}

func moduleNames(runs []*moduleRun) []string {
	names := make([]string, len(runs))
	for i, r := range runs {
		names[i] = r.name
	}
	return names
}

// wait blocks while the app runs. It returns the runtime failure of a
// required module, or nil when shutdown was requested. It starts the
// optional modules whose Init retry succeeded.
func (a *App) wait(ctx context.Context, exits chan *moduleRun, rt *retrier) *apperr.Error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-a.shutdownCh:
			return nil
		case r := <-rt.recovered:
			a.recoverModule(ctx, r, exits)
		case r := <-exits:
			if r.handled {
				continue
			}
			r.handled = true
			err := &apperr.Error{Module: r.name, Phase: apperr.PhaseStart, Code: apperr.CodeRuntimeFailed, Cause: errExitedUnexpectedly}
			switch {
			case r.startErr == nil:
			case r.startErr.Code == apperr.CodePanic:
				err = r.startErr
			default:
				err.Cause = r.startErr.Cause
			}
			a.setModuleState(r, moduleFailed)
			if r.optional {
				a.markDegraded(ctx, r, err)
				continue
			}
			a.logFailure(ctx, err)
			return err
		}
	}
}

// safeCall runs fn, converting an error into a *Error with code and a
// panic into a *Error with CodePanic.
func (a *App) safeCall(r *moduleRun, phase apperr.Phase, code apperr.Code, fn func() error) (err *apperr.Error) {
	defer func() {
		if rec := recover(); rec != nil {
			err = apperr.NewPanicError(r.name, phase, rec, debug.Stack())
		}
	}()
	if e := fn(); e != nil {
		return &apperr.Error{Module: r.name, Phase: phase, Code: code, Cause: e}
	}
	return nil
}

func (a *App) markDegraded(ctx context.Context, r *moduleRun, err *apperr.Error) {
	a.mu.Lock()
	a.degraded = append(a.degraded, r.name)
	a.mu.Unlock()
	a.log.Warn(ctx, "optional module failed, app degraded", "err", err)
	if stack := stackOf(err); len(stack) > 0 {
		a.log.Warn(ctx, "optional module panic stack", "module", r.name, "stack", string(stack))
	}
}

func (a *App) logFailure(ctx context.Context, err *apperr.Error) {
	a.log.Error(ctx, "module failed", "err", err)
	if stack := stackOf(err); len(stack) > 0 {
		a.log.Error(ctx, "module panic stack", "module", err.Module, "stack", string(stack))
	}
}

// stackOf returns the first panic stack in the error tree of err, e.g. from a
// goroutine that used Recover and whose error Start returned.
func stackOf(err error) []byte {
	if err == nil {
		return nil
	}
	if e, ok := err.(*apperr.Error); ok && len(e.Stack) > 0 { //nolint:errorlint // walks the tree itself
		return e.Stack
	}
	switch u := err.(type) { //nolint:errorlint // walks the tree itself
	case interface{ Unwrap() []error }:
		for _, inner := range u.Unwrap() {
			if stack := stackOf(inner); stack != nil {
				return stack
			}
		}
	case interface{ Unwrap() error }:
		return stackOf(u.Unwrap())
	}
	return nil
}

// printBanner prints the start-up banner once every module is ready.
func (a *App) printBanner(runs []*moduleRun, startedIn time.Duration) {
	degraded := a.Degraded()
	modules := make([]banner.Module, len(runs))
	for i, r := range runs {
		modules[i] = banner.Module{Name: r.name, Optional: r.optional, Degraded: slices.Contains(degraded, r.name)}
	}
	build := buildinfo.Read()
	banner.Print(a.banner, banner.Info{
		Name:        a.cfg.Name,
		Version:     a.cfg.Version,
		Environment: a.cfg.Environment,
		InstanceID:  a.cfg.InstanceID,
		Datacenter:  a.cfg.Datacenter,
		Addr:        a.cfg.Addr,
		GoVersion:   build.GoVersion,
		Commit:      build.ShortCommit(),
		Modules:     modules,
		StartedIn:   startedIn,
	})
}
