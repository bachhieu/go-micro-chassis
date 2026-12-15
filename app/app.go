package app

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	"go.opentelemetry.io/otel/metric"

	"github.com/bachhieu/go-micro-chassis/app/apperr"
	"github.com/bachhieu/go-micro-chassis/app/buildinfo"
	"github.com/bachhieu/go-micro-chassis/app/health"
	"github.com/bachhieu/go-micro-chassis/app/internal/banner"
	"github.com/bachhieu/go-micro-chassis/app/internal/registry"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// State is the lifecycle state of an App.
type State int

// App states, in order. An App runs once: Stopped and Failed are final.
const (
	StateCreated State = iota
	StateInitializing
	StateStarting
	StateRunning
	StateStopping
	// StateStopped means Run returned nil.
	StateStopped
	// StateFailed means Run returned an error.
	StateFailed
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
	case StateFailed:
		return "failed"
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
	// errStartupDeadline is the cause when the whole startup took longer
	// than WithTotalStartupTimeout.
	errStartupDeadline = fmt.Errorf("%w: app startup deadline passed", apperr.ErrStartupTimeout)
)

func interrupted(err *apperr.Error) bool {
	return err != nil && errors.Is(err.Cause, errInterrupted)
}

// Application is the lifecycle API of an App. Code that drives an app, such
// as chassis.Service, depends on this interface so tests can pass a fake.
type Application interface {
	// Register adds required modules, in order.
	Register(modules ...Module) error
	// RegisterOptional adds optional modules, in order.
	RegisterOptional(modules ...Module) error
	// Run starts every module and blocks until the app has stopped.
	Run(ctx context.Context) error
	// Shutdown asks a running app to stop and waits until it has stopped.
	Shutdown(ctx context.Context) error
	// Config returns the app config of this service instance.
	Config() Config
	// State returns the current lifecycle state.
	State() State
	// Ready reports whether the app takes traffic (readiness probe).
	Ready() bool
	// Live reports whether the app is alive (liveness probe).
	Live() bool
	// Started reports whether startup has finished (startup probe).
	Started() bool
	// Health returns the aggregated health of the modules.
	Health(ctx context.Context) health.Report
	// Running is closed once every module is ready.
	Running() <-chan struct{}
	// Done is closed when Run has returned.
	Done() <-chan struct{}
}

var _ Application = (*App)(nil)

// App runs modules through Validate → Init → Start → (running) → Stop.
//
// Modules are validated, initialized and started one by one in registration
// order, and stopped in reverse order. If a required module fails during
// startup, every module whose Init succeeded is stopped (in reverse order),
// whether it was started or not. Optional module failures only degrade the
// app; an optional module whose Init failed is retried in the background
// (see RetryConfig) and joins the app once it starts.
//
// An App runs once. Create it with New.
type App struct {
	cfg             Config
	cfgErr          error
	banner          banner.Config
	log             logger.Logger
	startupTimeout  time.Duration
	totalStartup    time.Duration // 0: no limit on the whole startup
	shutdownTimeout time.Duration
	retry           RetryConfig // Init retries of optional modules

	reg registry.Registry[Module]

	mu            sync.Mutex
	state         State
	cancelStartup context.CancelFunc
	cancelRetry   context.CancelFunc // stops the Init retries, set once running
	degraded      []string
	started       bool            // every module became ready once
	checker       *health.Checker // health checks, set once running

	healthTimeout time.Duration
	healthTTL     time.Duration

	meterProvider metric.MeterProvider // nil: the global provider
	metrics       *appMetrics          // set while the app metrics are registered

	// Guarded by mu: counts reported by the app metrics once they exist.
	transitions map[transition]int64
	regErrors   map[string]int64 // by reason

	closeLog     func() // closes the log file opened by New; nil if none
	closeLogOnce sync.Once

	shutdownOnce sync.Once
	shutdownCh   chan struct{}
	done         chan struct{}
	running      chan struct{} // closed once every module is ready
	err          error
}

// configPath is the --config flag: the config file New loads.
var configPath = flag.String("config", "config.yaml", "path of the config file")

// bootstrapOnce guards the config and logger setup done by New.
var bootstrapOnce sync.Once

// bootstrap loads the config and configures the logger, once, unless the
// config is already initialized. It returns the function that closes the log
// file to the first caller only.
func bootstrap() (closeLog func()) {
	bootstrapOnce.Do(func() {
		if config.Cfg() != nil {
			return
		}
		flag.Parse()
		file := configFile()
		if file != "" {
			config.MustInit(config.WithFile(file))
		} else {
			config.MustInit()
		}
		closeLog = logger.MustInit()
		if file == "" {
			logger.Default().Info(context.Background(), "no config file, running on defaults", "path", *configPath)
		}
	})
	return closeLog
}

// configFile returns the config file New loads: the --config flag when set,
// else config.yaml when it exists, else "" for the defaults.
func configFile() string {
	set := false
	flag.Visit(func(f *flag.Flag) { set = set || f.Name == "config" })
	if !set {
		if _, err := os.Stat(*configPath); errors.Is(err, fs.ErrNotExist) {
			return ""
		}
	}
	return *configPath
}

// New creates an App. Register modules, then call Run.
//
// Unless the config is already initialized, New loads the file given by
// --config and configures the logger from it. Without the flag, it loads
// config.yaml if the file exists and runs on the defaults otherwise. It
// panics if the file cannot be loaded. This happens once per process,
// even when New is called concurrently; the App that did it closes the log
// file when its Run returns.
func New(opts ...Option) *App {
	closeLog := bootstrap()

	a := &App{
		closeLog:        closeLog,
		log:             logger.Default(),
		banner:          banner.Config{Out: os.Stdout},
		startupTimeout:  DefaultStartupTimeout,
		retry:           RetryConfig{Initial: DefaultRetryInitial, Max: DefaultRetryMax},
		healthTimeout:   DefaultHealthTimeout,
		healthTTL:       DefaultHealthCacheTTL,
		shutdownTimeout: DefaultShutdownTimeout,
		shutdownCh:      make(chan struct{}),
		done:            make(chan struct{}),
		running:         make(chan struct{}),
	}
	for _, opt := range opts {
		opt(a)
	}
	a.cfg, a.cfgErr = resolveConfig(a.cfg, loadConfigSection, os.Getenv, os.Hostname)
	a.retry = a.retry.merge(a.cfg.OptionalRetry) // config wins over the options
	a.log = a.log.With(a.cfg.Attrs()...)
	if v := buildinfo.Read().Chassis; v != "" {
		a.log = a.log.With("chassis", v)
	}
	return a
}

// Config returns the app config of this service instance (the "app"
// section, completed from the environment), resolved by New.
func (a *App) Config() Config {
	return a.cfg
}

// Register adds required modules, in order. A required module that fails
// stops the whole app. Register fails after Run has been called.
func (a *App) Register(modules ...Module) error {
	return a.register(registry.Required, modules)
}

// RegisterOptional adds optional modules, in order. An optional module that
// fails is logged and reported by Degraded; the app keeps running. If its
// Init failed, Init is retried while the app runs (unless
// WithoutOptionalRetry): Init must then release what a failed call acquired,
// so that it can be called again.
func (a *App) RegisterOptional(modules ...Module) error {
	return a.register(registry.Optional, modules)
}

func (a *App) register(c registry.Criticality, modules []Module) error {
	if err := a.reg.Add(c, modules...); err != nil {
		a.countRegistrationError(err)
		return &apperr.Error{Phase: apperr.PhaseRegister, Code: apperr.CodeRegisterFailed, Cause: err}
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

// Live reports whether the process is alive: true until Run has returned,
// including during shutdown, so Kubernetes does not kill the process while
// it drains. Use it for the liveness probe.
func (a *App) Live() bool {
	s := a.State()
	return s != StateStopped && s != StateFailed
}

// Running is closed once every module is ready and the app is running. It
// stays closed after shutdown. It is never closed if startup fails: wait on
// Done as well.
//
//	select {
//	case <-a.Running(): // serving
//	case <-a.Done():    // startup failed, see Err
//	}
func (a *App) Running() <-chan struct{} {
	return a.running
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

// closeLogFile flushes and closes the log file opened by New, once, when
// Run returns. A record logged later to the file reopens it.
func (a *App) closeLogFile() {
	if a.closeLog != nil {
		a.closeLogOnce.Do(a.closeLog)
	}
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
