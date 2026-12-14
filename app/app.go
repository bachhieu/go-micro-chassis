package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"runtime/debug"
	"sync"
	"time"

	"github.com/bachhieu/go-micro-chassis/core/chassiserr"
	"github.com/bachhieu/go-micro-chassis/core/metadata"
	"github.com/bachhieu/go-micro-chassis/core/module"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// State is the lifecycle state of an App.
type State int

// App states, in order. An App runs once: Stopped is final.
const (
	StateCreated State = iota
	StateInitializing
	StateStarting
	StateRunning
	StateStopping
	StateStopped
)

// String returns the lowercase state name.
func (s State) String() string {
	switch s {
	case StateCreated:
		return "created"
	case StateInitializing:
		return "initializing"
	case StateStarting:
		return "starting"
	case StateRunning:
		return "running"
	case StateStopping:
		return "stopping"
	case StateStopped:
		return "stopped"
	default:
		return fmt.Sprintf("state(%d)", int(s))
	}
}

var (
	// errInterrupted marks a startup step aborted because shutdown was
	// requested.
	errInterrupted = errors.New("startup interrupted")
	// errExitedUnexpectedly is the cause when Start returns nil after ready
	// while the app is still running.
	errExitedUnexpectedly = errors.New("exited unexpectedly")
)

func interrupted(err *chassiserr.Error) bool {
	return err != nil && errors.Is(err.Cause, errInterrupted)
}

// App runs modules through Validate → Init → Start → (running) → Stop.
//
// Modules are validated, initialized and started one by one in registration
// order, and stopped in reverse order. If a required module fails during
// startup, every module whose Init succeeded is stopped (in reverse order),
// whether it was started or not. Optional module failures only degrade the
// app.
//
// An App runs once. Create it with New.
type App struct {
	info            metadata.Info
	infoErr         error
	banner          bannerConfig
	log             *slog.Logger
	startupTimeout  time.Duration
	shutdownTimeout time.Duration

	reg module.Registry[module.Module]

	mu            sync.Mutex
	state         State
	cancelStartup context.CancelFunc
	degraded      []string

	shutdownOnce sync.Once
	shutdownCh   chan struct{}
	done         chan struct{}
	err          error
}

// New creates an App. Register modules, then call Run.
func New(opts ...Option) *App {
	a := &App{
		log:             logger.L(),
		banner:          bannerConfig{out: os.Stdout},
		startupTimeout:  DefaultStartupTimeout,
		shutdownTimeout: DefaultShutdownTimeout,
		shutdownCh:      make(chan struct{}),
		done:            make(chan struct{}),
	}
	for _, opt := range opts {
		opt(a)
	}
	a.info, a.infoErr = resolveInfo(a.info, configInfo, os.Getenv, os.Hostname)
	a.log = a.log.With(a.info.Attrs()...)
	return a
}

// Info returns the metadata of this service instance, resolved by New.
func (a *App) Info() metadata.Info {
	return a.info
}

// Register adds required modules, in order. A required module that fails
// stops the whole app. Register fails after Run has been called.
func (a *App) Register(modules ...module.Module) error {
	return a.register(module.Required, modules)
}

// RegisterOptional adds optional modules, in order. An optional module that
// fails is logged and reported by Degraded; the app keeps running.
func (a *App) RegisterOptional(modules ...module.Module) error {
	return a.register(module.Optional, modules)
}

func (a *App) register(c module.Criticality, modules []module.Module) error {
	if err := a.reg.Add(c, modules...); err != nil {
		return &chassiserr.Error{Phase: chassiserr.PhaseRegister, Code: chassiserr.CodeRegisterFailed, Cause: err}
	}
	return nil
}

// State returns the current lifecycle state.
func (a *App) State() State {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.state
}

// Degraded returns the names of optional modules that have failed.
func (a *App) Degraded() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.degraded...)
}

// Done is closed when Run has returned.
func (a *App) Done() <-chan struct{} {
	return a.done
}

// Err returns the result of Run once Done is closed, nil before.
func (a *App) Err() error {
	select {
	case <-a.done:
		return a.err
	default:
		return nil
	}
}

// Shutdown asks a running app to stop and waits until it has stopped, or
// until ctx is done. It returns the same result as Run. Calling it again
// waits for the same shutdown. It returns chassiserr.ErrNotRunning if Run has not been
// called.
//
// The modules get the app's shutdown timeout, not ctx: ctx only bounds how
// long this call waits.
func (a *App) Shutdown(ctx context.Context) error {
	a.mu.Lock()
	if a.state == StateCreated {
		a.mu.Unlock()
		return chassiserr.ErrNotRunning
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
		cancel := a.cancelStartup
		a.mu.Unlock()
		if cancel != nil {
			cancel()
		}
	})
}

// Run starts every module and blocks until the app has stopped. The app
// stops when ctx is cancelled (e.g. by signal.NotifyContext), when Shutdown
// is called, or when a required module fails.
//
// Run returns nil after a clean shutdown, chassiserr.ErrAlreadyRunning if called more
// than once, and otherwise a *chassiserr.AggregateError with every module failure.
// Modules get contexts that keep the values of ctx, plus the instance
// metadata (metadata.FromContext), but are not cancelled with it; stopping
// happens through Stop.
func (a *App) Run(ctx context.Context) (err error) {
	a.mu.Lock()
	if a.state != StateCreated {
		a.mu.Unlock()
		return chassiserr.ErrAlreadyRunning
	}
	a.state = StateInitializing
	begin := time.Now()
	ctx = metadata.NewContext(ctx, a.info)
	startupCtx, cancelStartup := context.WithCancel(ctx)
	a.cancelStartup = cancelStartup
	a.mu.Unlock()

	defer func() {
		cancelStartup()
		a.mu.Lock()
		a.state = StateStopped
		a.err = err
		a.mu.Unlock()
		close(a.done)
	}()
	if a.infoErr != nil {
		e := &chassiserr.Error{Phase: chassiserr.PhaseValidate, Code: chassiserr.CodeValidateFailed, Cause: a.infoErr}
		a.logFailure(e)
		return &chassiserr.AggregateError{Errors: []*chassiserr.Error{e}}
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

	a.log.Info("app starting", "metadata", a.info, "modules", moduleNames(runs))

	failure := a.startup(startupCtx, runs, exits)

	var errs []*chassiserr.Error
	if failure == nil && startupCtx.Err() == nil {
		a.setState(StateRunning)
		a.log.Info("app running", "started_in", time.Since(begin).Round(time.Millisecond))
		a.printBanner(runs, time.Since(begin))
		if runtimeErr := a.wait(ctx, exits); runtimeErr != nil {
			errs = append(errs, runtimeErr)
		}
	}

	a.setState(StateStopping)
	a.log.Info("app stopping")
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
		a.log.Error("app stopped with errors", "errors", len(errs))
		return &chassiserr.AggregateError{Errors: errs}
	}
	a.log.Info("app stopped")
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
	m        module.Module
	name     string
	optional bool

	// ctx is cancelled only to abort the module hard (timeouts).
	ctx    context.Context
	cancel context.CancelFunc

	skipped     bool // failed Validate or Init: never started or stopped
	initialized bool // Init succeeded: Stop must be called

	started   bool
	startDone chan struct{}
	startErr  *chassiserr.Error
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
			optional:  e.Criticality == module.Optional,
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

// startup validates, initializes and starts the modules. It returns the
// failure of a required module, or nil when every required module started or
// when shutdown was requested meanwhile.
func (a *App) startup(ctx context.Context, runs []*moduleRun, exits chan<- *moduleRun) *chassiserr.Error {
	for _, r := range runs {
		v, ok := r.m.(module.Validator)
		if !ok {
			continue
		}
		err := a.callWithTimeout(ctx, r, chassiserr.PhaseValidate, chassiserr.CodeValidateFailed, v.Validate)
		if failure := a.handleStartupError(r, err); failure != nil || interrupted(err) {
			return failure
		}
	}

	for _, r := range runs {
		if r.skipped {
			continue
		}
		err := a.callWithTimeout(ctx, r, chassiserr.PhaseInit, chassiserr.CodeInitFailed, r.m.Init)
		if err == nil {
			r.initialized = true
			continue
		}
		if failure := a.handleStartupError(r, err); failure != nil || interrupted(err) {
			return failure
		}
	}

	a.setState(StateStarting)
	for _, r := range runs {
		if r.skipped {
			continue
		}
		err := a.start(ctx, r, exits)
		if err == nil {
			a.log.Info("module ready", "module", r.name)
			continue
		}
		if interrupted(err) {
			return nil
		}
		if r.optional {
			a.markDegraded(r, err) // stays initialized: Stop is still called
			continue
		}
		a.logFailure(err)
		return err
	}
	return nil
}

// handleStartupError deals with a Validate or Init error. It returns the
// error if the module is required, and marks optional modules as skipped.
func (a *App) handleStartupError(r *moduleRun, err *chassiserr.Error) *chassiserr.Error {
	switch {
	case err == nil:
		return nil
	case interrupted(err):
		return nil
	case r.optional:
		r.skipped = true
		a.markDegraded(r, err)
		return nil
	default:
		a.logFailure(err)
		return err
	}
}

// callWithTimeout runs fn with the startup timeout and recovers panics. A
// module that ignores ctx and hangs is abandoned once the timeout passes.
func (a *App) callWithTimeout(ctx context.Context, r *moduleRun, phase chassiserr.Phase, code chassiserr.Code, fn func(context.Context) error) *chassiserr.Error {
	cctx, cancel := context.WithTimeout(ctx, a.startupTimeout)
	defer cancel()

	done := make(chan *chassiserr.Error, 1)
	go func() { done <- a.safeCall(r, phase, code, func() error { return fn(cctx) }) }()

	select {
	case err := <-done:
		if err != nil && ctx.Err() != nil {
			return &chassiserr.Error{Module: r.name, Phase: phase, Code: code, Cause: errInterrupted}
		}
		return err
	case <-cctx.Done():
		if ctx.Err() != nil {
			return &chassiserr.Error{Module: r.name, Phase: phase, Code: code, Cause: errInterrupted}
		}
		return &chassiserr.Error{Module: r.name, Phase: phase, Code: chassiserr.CodeTimeout, Cause: chassiserr.ErrStartupTimeout}
	}
}

// start launches Start in its own goroutine and waits until the module is
// ready, Start returns, the startup timeout passes or shutdown is requested.
func (a *App) start(ctx context.Context, r *moduleRun, exits chan<- *moduleRun) *chassiserr.Error {
	r.started = true
	ready := func() { r.readyOnce.Do(func() { close(r.readyCh) }) }
	go func() {
		r.startErr = a.safeCall(r, chassiserr.PhaseStart, chassiserr.CodeStartFailed, func() error { return r.m.Start(r.ctx, ready) })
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
		return &chassiserr.Error{Module: r.name, Phase: chassiserr.PhaseStart, Code: chassiserr.CodeTimeout, Cause: chassiserr.ErrStartupTimeout}
	case <-ctx.Done():
		r.cancel() // abort the start; Stop is still called
		r.handled = true
		return &chassiserr.Error{Module: r.name, Phase: chassiserr.PhaseStart, Code: chassiserr.CodeStartFailed, Cause: errInterrupted}
	}
}

// wait blocks while the app runs. It returns the runtime failure of a
// required module, or nil when shutdown was requested.
func (a *App) wait(ctx context.Context, exits <-chan *moduleRun) *chassiserr.Error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-a.shutdownCh:
			return nil
		case r := <-exits:
			if r.handled {
				continue
			}
			r.handled = true
			err := &chassiserr.Error{Module: r.name, Phase: chassiserr.PhaseStart, Code: chassiserr.CodeRuntimeFailed, Cause: errExitedUnexpectedly}
			switch {
			case r.startErr == nil:
			case r.startErr.Code == chassiserr.CodePanic:
				err = r.startErr
			default:
				err.Cause = r.startErr.Cause
			}
			if r.optional {
				a.markDegraded(r, err)
				continue
			}
			a.logFailure(err)
			return err
		}
	}
}

// stopAll stops every initialized module in reverse order within the
// shutdown timeout and returns the failures of required modules.
func (a *App) stopAll(base context.Context, runs []*moduleRun) []*chassiserr.Error {
	ctx, cancel := context.WithTimeout(base, a.shutdownTimeout)
	defer cancel()

	var errs []*chassiserr.Error
	for i := len(runs) - 1; i >= 0; i-- {
		r := runs[i]
		if !r.initialized {
			r.cancel()
			continue
		}
		err := a.stop(ctx, r)
		r.cancel()
		if err == nil {
			a.log.Info("module stopped", "module", r.name)
			continue
		}
		if r.optional {
			a.log.Warn("optional module failed to stop", "err", err)
			continue
		}
		a.logFailure(err)
		errs = append(errs, err)
	}
	return errs
}

// stop calls Stop and waits for both Stop and Start to return. When the
// deadline passes (or has already passed because earlier modules used the
// budget) it cancels the module's context and waits stopGrace more; only a
// module that is still not done after that is reported as a timeout.
func (a *App) stop(ctx context.Context, r *moduleRun) *chassiserr.Error {
	stopDone := make(chan *chassiserr.Error, 1)
	go func() {
		stopDone <- a.safeCall(r, chassiserr.PhaseStop, chassiserr.CodeStopFailed, func() error { return r.m.Stop(ctx) })
	}()

	var startDone <-chan struct{}
	if r.started {
		startDone = r.startDone
	}
	var stopErr *chassiserr.Error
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
			return &chassiserr.Error{Module: r.name, Phase: chassiserr.PhaseStop, Code: chassiserr.CodeTimeout, Cause: chassiserr.ErrShutdownTimeout}
		}
		a.log.Warn("module stopped after the shutdown deadline", "module", r.name)
	}
	if stopErr != nil {
		return stopErr
	}
	// Start returned an error while stopping (e.g. a server that failed to
	// drain); report it unless it was already handled.
	if r.started && !r.handled && r.startErr != nil {
		r.handled = true
		return &chassiserr.Error{Module: r.name, Phase: chassiserr.PhaseStop, Code: chassiserr.CodeStopFailed, Cause: r.startErr.Cause, Stack: r.startErr.Stack}
	}
	return nil
}

// safeCall runs fn, converting an error into a *chassiserr.Error with code and a
// panic into a *chassiserr.Error with chassiserr.CodePanic.
func (a *App) safeCall(r *moduleRun, phase chassiserr.Phase, code chassiserr.Code, fn func() error) (err *chassiserr.Error) {
	defer func() {
		if rec := recover(); rec != nil {
			err = chassiserr.NewPanic(r.name, phase, rec, debug.Stack())
		}
	}()
	if e := fn(); e != nil {
		return &chassiserr.Error{Module: r.name, Phase: phase, Code: code, Cause: e}
	}
	return nil
}

func (a *App) markDegraded(r *moduleRun, err *chassiserr.Error) {
	a.mu.Lock()
	a.degraded = append(a.degraded, r.name)
	a.mu.Unlock()
	a.log.Warn("optional module failed, app degraded", "err", err)
	if stack := stackOf(err); len(stack) > 0 {
		a.log.Warn("optional module panic stack", "module", r.name, "stack", string(stack))
	}
}

func (a *App) logFailure(err *chassiserr.Error) {
	a.log.Error("module failed", "err", err)
	if stack := stackOf(err); len(stack) > 0 {
		a.log.Error("module panic stack", "module", err.Module, "stack", string(stack))
	}
}

// stackOf returns the first panic stack in the error tree of err, e.g. from a
// goroutine that used chassiserr.Recover and whose error Start returned.
func stackOf(err error) []byte {
	if err == nil {
		return nil
	}
	if e, ok := err.(*chassiserr.Error); ok && len(e.Stack) > 0 { //nolint:errorlint // walks the tree itself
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
