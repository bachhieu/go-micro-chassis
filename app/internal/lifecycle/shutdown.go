package lifecycle

import (
	"context"
	"slices"
	"time"

	"github.com/bachhieu/go-micro-chassis/app/apperr"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// stopGrace is how long stop still waits for a module after cancelling its
// context once the shutdown deadline has passed.
const stopGrace = time.Second

// Stop stops the modules, after the drain delay if the app was asked to stop
// while running, and ends the run. failure is the one Start or Wait
// returned, if any. Stop returns it with the failures of the modules to
// stop, as an *AggregateError, or nil when there is none. It closes the log
// file after the last record.
func (l *Lifecycle) Stop(ctx context.Context, failure *apperr.Error) error {
	started := l.State() == StateRunning
	l.setState(StateStopping)
	logger.Info(ctx, "app stopping")
	stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), l.cfg.ShutdownTimeout)
	defer cancel()
	if started && failure == nil && l.cfg.DrainDelay > 0 {
		logger.Info(ctx, "app draining: not ready, still serving", "drain_delay", l.cfg.DrainDelay)
		time.Sleep(l.cfg.DrainDelay)
	}
	errs := l.stopAll(stopCtx)

	if failure != nil {
		if !started { // the modules were stopped to roll the startup back
			for _, e := range errs {
				failure.Rollback = append(failure.Rollback, e)
			}
			errs = nil
		}
		errs = append([]*apperr.Error{failure}, errs...)
	}
	var err error
	state := StateStopped
	if len(errs) > 0 {
		err, state = &apperr.AggregateError{Errors: errs}, StateFailed
		logger.Error(ctx, "app stopped with errors", "errors", len(errs))
	} else {
		logger.Info(ctx, "app stopped")
	}
	l.metrics.Stop()
	logger.Close()

	l.mu.Lock()
	defer l.mu.Unlock()
	l.state, l.err = state, err
	return err
}

// stopAll stops every initialized module in reverse order within the
// deadline of ctx and returns the failures of required modules.
func (l *Lifecycle) stopAll(ctx context.Context) []*apperr.Error {
	var errs []*apperr.Error
	for _, m := range slices.Backward(l.modules) {
		if !m.initialized {
			m.cancel()
			continue
		}
		// A module that failed stays failed; Stop still releases what it holds.
		failed := m.state == moduleFailed
		if !failed {
			l.setModuleState(m, moduleStopping)
		}
		begin := time.Now()
		err := l.stop(ctx, m)
		took := time.Since(begin)
		m.cancel()
		l.metrics.RecordShutdown(ctx, m.name, took)
		if err == nil {
			if !failed {
				l.setModuleState(m, moduleStopped)
			}
			logger.Info(ctx, "module stopped", "module", m.name, "duration", took.Round(time.Microsecond))
			continue
		}
		l.setModuleState(m, moduleFailed)
		if m.optional {
			logger.Warn(ctx, "optional module failed to stop", "err", err)
			continue
		}
		l.logFailure(ctx, err)
		errs = append(errs, err)
	}
	return errs
}

// stop calls Stop and waits for both Stop and Start to return. When the
// deadline passes (or has already passed because earlier modules used the
// budget) it cancels the module's context and waits stopGrace more; only a
// module that is still not done after that is reported as a timeout.
func (l *Lifecycle) stop(ctx context.Context, m *module) *apperr.Error {
	stopDone := make(chan *apperr.Error, 1)
	go func() {
		stopDone <- m.call(apperr.PhaseStop, apperr.CodeStopFailed, func() error { return m.impl.Stop(ctx) })
	}()

	var startDone <-chan struct{}
	if m.started {
		startDone = m.startDone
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
		m.cancel()
		grace, cancel := context.WithTimeout(context.Background(), stopGrace)
		defer cancel()
		if !waitBoth(grace.Done()) {
			return &apperr.Error{Module: m.name, Phase: apperr.PhaseStop, Code: apperr.CodeTimeout, Cause: apperr.ErrShutdownTimeout}
		}
		logger.Warn(ctx, "module stopped after the shutdown deadline", "module", m.name)
	}
	if stopErr != nil {
		return stopErr
	}
	// Start returned an error while stopping (e.g. a server that failed to
	// drain); report it unless it was already handled.
	if m.started && !m.handled && m.startErr != nil {
		m.handled = true
		return &apperr.Error{Module: m.name, Phase: apperr.PhaseStop, Code: apperr.CodeStopFailed, Cause: m.startErr.Cause, Stack: m.startErr.Stack}
	}
	return nil
}
