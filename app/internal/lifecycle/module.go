package lifecycle

import (
	"context"
	"errors"
	"runtime/debug"
	"sync"
	"time"

	"github.com/bachhieu/go-micro-chassis/app/apperr"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// moduleState is the state of one module, reported by the
// chassis.module.state metric.
type moduleState string

const (
	moduleCreated     moduleState = "created"
	moduleInitialized moduleState = "initialized"
	moduleRunning     moduleState = "running"
	moduleStopping    moduleState = "stopping"
	moduleStopped     moduleState = "stopped"
	moduleFailed      moduleState = "failed"
)

// moduleStates returns every state a module can have in a Snapshot.
func moduleStates() []string {
	return []string{
		string(moduleCreated), string(moduleInitialized), string(moduleRunning),
		string(moduleStopping), string(moduleStopped), string(moduleFailed),
	}
}

// module is the runtime state of one module. Only the goroutine that runs
// the app reads or writes it, except startErr, which the Start goroutine
// writes before closing startDone.
type module struct {
	impl     Module
	name     string
	optional bool

	state       moduleState   // written under Lifecycle.mu
	startupTook time.Duration // Validate + Init + Start until ready

	// ctx is cancelled only to abort the module hard (timeouts).
	ctx    context.Context
	cancel context.CancelFunc

	initialized bool // Init succeeded: Stop must be called, also when state is moduleFailed
	retryInit   bool // optional, Init failed: retried while the app runs

	started   bool // Start was called
	startDone chan struct{}
	startErr  *apperr.Error
	readyCh   chan struct{}
	readyOnce sync.Once
	handled   bool // Start's return has been dealt with
}

func newModule(impl Module, name string, optional bool) *module {
	return &module{
		impl:      impl,
		name:      name,
		optional:  optional,
		state:     moduleCreated,
		startDone: make(chan struct{}),
		readyCh:   make(chan struct{}),
	}
}

func (l *Lifecycle) setModuleState(m *module, to moduleState) {
	l.mu.Lock()
	from := m.state
	m.state = to
	l.mu.Unlock()
	if from != to {
		l.metrics.CountTransition(m.name, string(from), string(to))
	}
}

// callWithTimeout runs fn with the startup timeout and recovers panics. A
// module that ignores ctx and hangs is abandoned once the timeout passes.
func (l *Lifecycle) callWithTimeout(ctx context.Context, m *module, phase apperr.Phase, code apperr.Code, fn func(context.Context) error) *apperr.Error {
	cctx, cancel := context.WithTimeout(ctx, l.cfg.StartupTimeout)
	defer cancel()

	done := make(chan *apperr.Error, 1)
	go func() { done <- m.call(phase, code, func() error { return fn(cctx) }) }()

	select {
	case err := <-done:
		if err != nil && ctx.Err() != nil {
			return m.aborted(ctx, phase, code)
		}
		return err
	case <-cctx.Done():
		if ctx.Err() != nil {
			return m.aborted(ctx, phase, code)
		}
		return &apperr.Error{Module: m.name, Phase: phase, Code: apperr.CodeTimeout, Cause: apperr.ErrStartupTimeout}
	}
}

// call runs fn, converting an error into a *Error with code and a panic
// into a *Error with CodePanic.
func (m *module) call(phase apperr.Phase, code apperr.Code, fn func() error) (err *apperr.Error) {
	defer func() {
		if rec := recover(); rec != nil {
			err = apperr.NewPanicError(m.name, phase, rec, debug.Stack())
		}
	}()
	if e := fn(); e != nil {
		return &apperr.Error{Module: m.name, Phase: phase, Code: code, Cause: e}
	}
	return nil
}

// start launches Start in its own goroutine and waits until the module is
// ready, Start returns, the startup timeout passes or ctx is done.
func (l *Lifecycle) start(ctx context.Context, m *module) *apperr.Error {
	m.started = true
	ready := func() { m.readyOnce.Do(func() { close(m.readyCh) }) }
	go func() {
		m.startErr = m.call(apperr.PhaseStart, apperr.CodeStartFailed, func() error { return m.impl.Start(m.ctx, ready) })
		close(m.startDone)
		l.exits <- m
	}()

	timer := time.NewTimer(l.cfg.StartupTimeout)
	defer timer.Stop()

	select {
	case <-m.readyCh:
		return nil
	case <-m.startDone: // without an error: no background work, so ready
		m.handled = true
		return m.startErr
	case <-timer.C:
		m.cancel()
		m.handled = true // the error Start returns after this is expected
		return &apperr.Error{Module: m.name, Phase: apperr.PhaseStart, Code: apperr.CodeTimeout, Cause: apperr.ErrStartupTimeout}
	case <-ctx.Done():
		m.cancel() // abort the start; Stop is still called
		m.handled = true
		return m.aborted(ctx, apperr.PhaseStart, apperr.CodeStartFailed)
	}
}

// aborted is the error of a startup step cut short because the startup ctx
// is done: the whole-startup deadline passed, or shutdown was requested.
func (m *module) aborted(ctx context.Context, phase apperr.Phase, code apperr.Code) *apperr.Error {
	if errors.Is(context.Cause(ctx), errStartupDeadline) {
		return &apperr.Error{Module: m.name, Phase: phase, Code: apperr.CodeTimeout, Cause: errStartupDeadline}
	}
	return &apperr.Error{Module: m.name, Phase: phase, Code: code, Cause: errInterrupted}
}

func interrupted(err *apperr.Error) bool {
	return err != nil && errors.Is(err.Cause, errInterrupted)
}

// fail marks m as failed. It degrades the app when m is optional and
// returns nil; otherwise it returns err.
func (l *Lifecycle) fail(ctx context.Context, m *module, err *apperr.Error) *apperr.Error {
	l.setModuleState(m, moduleFailed)
	if !m.optional || errors.Is(err.Cause, errStartupDeadline) {
		l.logFailure(ctx, err)
		return err
	}
	l.mu.Lock()
	l.degraded = append(l.degraded, m.name)
	l.mu.Unlock()
	logger.Warn(ctx, "optional module failed, app degraded", "err", err)
	if stack := stackOf(err); len(stack) > 0 {
		logger.Warn(ctx, "optional module panic stack", "module", m.name, "stack", string(stack))
	}
	return nil
}

func (l *Lifecycle) logFailure(ctx context.Context, err *apperr.Error) {
	logger.Error(ctx, "module failed", "err", err)
	if stack := stackOf(err); len(stack) > 0 {
		logger.Error(ctx, "module panic stack", "module", err.Module, "stack", string(stack))
	}
}

// stackOf returns the first panic stack in the error tree of err, e.g. from a
// goroutine that used app.Recover and whose error Start returned.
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
