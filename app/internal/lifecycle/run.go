package lifecycle

import (
	"context"
	"fmt"
	"net"
	"time"

	"github.com/bachhieu/go-micro-chassis/app/apperr"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// Begin closes the registration and lets Cancel call cancel, which must
// cancel the ctx of Start and Wait. It returns false if it was called
// before.
func (l *Lifecycle) Begin(cancel context.CancelFunc) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.state != StateCreated {
		return false
	}
	l.state, l.cancel = StateInitializing, cancel
	return true
}

// Cancel asks the app to stop. It returns false if it has not begun.
func (l *Lifecycle) Cancel() bool {
	l.mu.Lock()
	cancel := l.cancel
	l.mu.Unlock()
	if cancel == nil {
		return false
	}
	cancel()
	return true
}

// Start validates, initializes and starts the modules, then moves the app to
// StateRunning. It returns the failure of a required module, or nil when
// the app runs or when ctx was cancelled.
func (l *Lifecycle) Start(ctx context.Context) *apperr.Error {
	begin := time.Now()
	names := make([]string, len(l.modules))
	for i, m := range l.modules {
		names[i] = m.name
	}

	base := context.WithoutCancel(ctx) // modules stop through Stop, not ctx
	for _, m := range l.modules {
		m.ctx, m.cancel = context.WithCancel(base)
	}

	startCtx := ctx
	if l.cfg.TotalStartupTimeout > 0 {
		var cancel context.CancelFunc
		startCtx, cancel = context.WithTimeoutCause(ctx, l.cfg.TotalStartupTimeout, errStartupDeadline)
		defer cancel()
	}
	if failure := l.initAll(startCtx); failure != nil || ctx.Err() != nil {
		return failure
	}
	l.setState(StateStarting)
	if failure := l.startAll(startCtx); failure != nil || ctx.Err() != nil {
		return failure
	}

	l.setState(StateRunning)
	// After Init, so a metrics SDK installed by a module (observability) is
	// the provider used.
	l.metrics.Start(ctx, moduleStates(), l.Snapshot)
	logger.Info(ctx, "app running", "started_in", time.Since(begin).Round(time.Millisecond))
	return nil
}

// initAll validates and initializes the modules in order, then checks that
// no two of them would listen on one port.
func (l *Lifecycle) initAll(ctx context.Context) *apperr.Error {
	fmt.Println("-------------------- VALIDATE --------------------")
	for _, m := range l.modules {
		v, ok := m.impl.(Validator)
		if !ok {
			continue
		}
		begin := time.Now()
		err := l.callWithTimeout(ctx, m, apperr.PhaseValidate, apperr.CodeValidateFailed, v.Validate)
		m.startupTook += time.Since(begin)
		if interrupted(err) {
			return nil
		}
		if err != nil {
			if failure := l.fail(ctx, m, err); failure != nil {
				return failure
			}
		}
	}

	fmt.Println("---------------------- INIT ----------------------")
	for _, m := range l.modules {
		if m.state != moduleCreated {
			continue
		}
		begin := time.Now()
		err := l.callWithTimeout(ctx, m, apperr.PhaseInit, apperr.CodeInitFailed, m.impl.Init)
		took := time.Since(begin)
		m.startupTook += took
		if interrupted(err) {
			return nil
		}
		if err != nil {
			if failure := l.fail(ctx, m, err); failure != nil {
				return failure
			}
			m.retryInit = l.cfg.OptionalRetry.Enabled
			continue
		}
		m.initialized = true
		l.setModuleState(m, moduleInitialized)
		logger.Info(ctx, "module initialized", "module", m.name, "took", took.Round(time.Microsecond))
	}

	// Two servers on one port: fail before anything binds. An optional
	// module is skipped instead; it was initialized, so Stop still runs.
	for {
		m, err := l.addrConflict()
		if err == nil {
			return nil
		}
		if failure := l.fail(ctx, m, err); failure != nil {
			return failure
		}
	}
}

// addrConflict returns the first module that would listen on the port of an
// earlier one.
func (l *Lifecycle) addrConflict() (*module, *apperr.Error) {
	type bound struct{ module, host, port string } // host "": every interface
	var seen []bound
	for _, m := range l.modules {
		ln, ok := m.impl.(Listener)
		if !ok || m.state != moduleInitialized {
			continue
		}
		addr := ln.ListenAddr()
		host, port, err := net.SplitHostPort(addr)
		if err != nil || port == "" || port == "0" {
			continue // unix socket, or no fixed port
		}
		switch host {
		case "localhost":
			host = "127.0.0.1"
		case "0.0.0.0", "::":
			host = ""
		}
		for _, b := range seen {
			if b.port == port && (b.host == host || b.host == "" || host == "") {
				return m, &apperr.Error{
					Module: m.name,
					Phase:  apperr.PhaseInit,
					Code:   apperr.CodeAddrConflict,
					Cause:  fmt.Errorf("%w: %s is already used by module %q", apperr.ErrAddrConflict, addr, b.module),
				}
			}
		}
		seen = append(seen, bound{m.name, host, port})
	}
	return nil, nil
}

// startAll starts the initialized modules in order, each once the previous
// one is ready.
func (l *Lifecycle) startAll(ctx context.Context) *apperr.Error {
	fmt.Println("--------------------- READY ----------------------")
	l.exits = make(chan *module, len(l.modules))
	for _, m := range l.modules {
		if m.state != moduleInitialized {
			continue
		}
		begin := time.Now()
		err := l.start(ctx, m)
		m.startupTook += time.Since(begin)
		if interrupted(err) {
			return nil
		}
		if err != nil {
			if failure := l.fail(ctx, m, err); failure != nil {
				return failure
			}
			continue
		}
		l.setModuleState(m, moduleRunning)
		l.addCheck(m)
		l.metrics.RecordStartup(m.name, m.startupTook)
		logger.Info(ctx, "module ready", "module", m.name, "took", m.startupTook.Round(time.Microsecond))
	}
	return nil
}

// Wait blocks while the modules run. It returns the failure of a required
// module, or nil once ctx is done. Meanwhile it retries Init of the optional
// modules that failed it and starts those that recover.
func (l *Lifecycle) Wait(ctx context.Context) *apperr.Error {
	recovered, stopRetries := l.retryOptional(ctx)
	defer stopRetries()
	for {
		select {
		case <-ctx.Done():
			return nil
		case m := <-recovered:
			l.recoverModule(ctx, m)
		case m := <-l.exits:
			if m.handled {
				continue
			}
			m.handled = true
			err := &apperr.Error{Module: m.name, Phase: apperr.PhaseStart, Code: apperr.CodeRuntimeFailed, Cause: ErrExitedUnexpectedly}
			switch {
			case m.startErr == nil:
			case m.startErr.Code == apperr.CodePanic:
				err = m.startErr
			default:
				err.Cause = m.startErr.Cause
			}
			if failure := l.fail(ctx, m, err); failure != nil {
				return failure
			}
		}
	}
}
