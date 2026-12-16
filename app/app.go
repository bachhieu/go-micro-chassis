// Package app is the application runtime of go-micro-chassis: it registers
// modules and drives them through a deterministic lifecycle:
//
//	Register → Validate → Init → Start → (running) → Stop
//
// Business logic stays in the service; app only orchestrates its modules,
// which implement Module. Config is the "app" config section.
//
// Sub-packages: apperr (errors, codes), health (probes), buildinfo (version
// of the binary).
package app

import (
	"context"
	"fmt"
	"os"
	"runtime/debug"
	"slices"
	"time"

	"github.com/bachhieu/go-micro-chassis/app/apperr"
	"github.com/bachhieu/go-micro-chassis/app/buildinfo"
	"github.com/bachhieu/go-micro-chassis/app/health"
	"github.com/bachhieu/go-micro-chassis/app/internal/banner"
	"github.com/bachhieu/go-micro-chassis/app/internal/bootstrap"
	"github.com/bachhieu/go-micro-chassis/app/internal/lifecycle"
	"github.com/bachhieu/go-micro-chassis/app/internal/metrics"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// App runs modules through Validate → Init → Start → (running) → Stop.
//
// Modules are validated, initialized and started one by one in registration
// order, and stopped in reverse order. If a required module fails during
// startup, every module whose Init succeeded is stopped (in reverse order),
// whether it was started or not. Optional module failures only degrade the
// app; an optional module whose Init failed is retried in the background
// (app config section app.lifecycle.optional_retry) and joins the app once it starts.
//
// An App runs once. Create it with New.
type App struct {
	config    Config
	log       logger.Logger
	metrics   *metrics.Metrics
	lifecycle *lifecycle.Lifecycle
	running   chan struct{} // closed once every module is ready
	done      chan struct{} // closed when Run has returned
}

var (
	_ Application   = (*App)(nil)
	_ health.Prober = (*App)(nil)
)

// New creates an App. Register modules, then call Run.
//
// Unless the config is already initialized, New loads the file given by
// --config and configures the logger from it. Without the flag, it loads
// config.yaml if the file exists and runs on the defaults otherwise. It
// panics if the file cannot be loaded. This happens once per process,
// even when New is called concurrently; the App that did it closes the log
// file when its Run returns.
func New(opts ...Option) *App {
	closeLog := bootstrap.Run()
	o := newOptions(opts)

	file := o.config // the options it does not set
	cfgErr := o.unmarshal(ConfigSection, &file)
	cfg := o.config.Merge(file).resolve(os.Getenv, os.Hostname) // WithName and WithVersion win over the file
	cfg.Lifecycle = file.Lifecycle                              // the file wins

	log := o.log.With(cfg.Attrs()...)
	m := metrics.New(MeterName, o.meterProvider)
	return &App{
		config:    cfg,
		log:       log,
		metrics:   m,
		lifecycle: lifecycle.New(cfg.Lifecycle, cfgErr, log, closeLog, m),
		running:   make(chan struct{}),
		done:      make(chan struct{}),
	}
}

// Register adds required modules, in order. A required module that fails
// stops the whole app. Register fails after Run has been called.
func (a *App) Register(modules ...Module) error {
	return a.lifecycle.Register(false, modules...)
}

// RegisterOptional adds optional modules, in order. An optional module that
// fails is logged and reported by Degraded; the app keeps running. If its
// Init failed, Init is retried while the app runs (unless
// WithoutOptionalRetry): Init must then release what a failed call acquired,
// so that it can be called again.
func (a *App) RegisterOptional(modules ...Module) error {
	return a.lifecycle.Register(true, modules...)
}

// Run starts every module and blocks until the app has stopped. The app
// stops when ctx is cancelled (e.g. by signal.NotifyContext), when Shutdown
// is called, or when a required module fails.
//
// Run returns nil after a clean shutdown, ErrAlreadyRunning if called more
// than once, and otherwise a *AggregateError with every module failure.
// Modules get contexts that keep the values of ctx, plus the app
// config (ConfigFromContext), but are not cancelled with it; stopping
// happens through Stop.
func (a *App) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ContextWithConfig(ctx, a.config)) // done: stop the app
	defer cancel()
	if !a.lifecycle.Begin(cancel) {
		return apperr.ErrAlreadyRunning
	}
	defer close(a.done)
	defer a.metrics.Stop()

	begin := time.Now()
	a.log.Info(ctx, "app starting", "app", a.config, "build", buildinfo.Read(), "modules", a.moduleNames())
	failure := a.lifecycle.Start(ctx)
	if failure == nil && ctx.Err() == nil {
		a.ready(ctx, time.Since(begin))
		failure = a.lifecycle.Wait(ctx)
	}
	return a.lifecycle.Stop(ctx, failure)
}

func (a *App) ready(ctx context.Context, startedIn time.Duration) {
	// After Init, so a metrics SDK installed by a module (observability) is
	// the provider used.
	if err := a.metrics.Start(ctx, lifecycle.ModuleStates(), a.lifecycle.Snapshot); err != nil {
		a.log.Warn(ctx, "app metrics disabled", "err", err)
	}
	close(a.running)
	banner.Print(a.bannerInfo(startedIn))
}

// Shutdown asks a running app to stop and waits until it has stopped, or
// until ctx is done. It returns the same result as Run. Calling it again
// waits for the same shutdown. It returns ErrNotRunning if Run has not been
// called.
//
// The modules get the app's shutdown timeout, not ctx: ctx only bounds how
// long this call waits.
func (a *App) Shutdown(ctx context.Context) error {
	if !a.lifecycle.Cancel() {
		return apperr.ErrNotRunning
	}
	select {
	case <-a.done:
		return a.lifecycle.Err()
	case <-ctx.Done():
		return fmt.Errorf("chassis: waiting for shutdown: %w", ctx.Err())
	}
}

// Config returns the app config of this service instance: the "app" section,
// completed from the environment by New.
func (a *App) Config() Config { return a.config }

// State returns the current lifecycle state.
func (a *App) State() lifecycle.State { return a.lifecycle.State() }

// Degraded returns the names of optional modules that have failed.
func (a *App) Degraded() []string { return a.lifecycle.Degraded() }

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
		return a.lifecycle.Err()
	default:
		return nil
	}
}

// Live reports whether the process is alive: true until Run has returned,
// including during shutdown, so Kubernetes does not kill the process while
// it drains. Use it for the liveness probe.
func (a *App) Live() bool {
	s := a.State()
	return s != lifecycle.StateStopped && s != lifecycle.StateFailed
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
func (a *App) Health(ctx context.Context) health.Report { return a.lifecycle.Health(ctx) }

// Ready reports whether the app takes traffic: it is running and no
// required module is unhealthy (see Health). It is false as soon as
// shutdown starts. Use it for the readiness probe.
func (a *App) Ready() bool {
	if a.State() != lifecycle.StateRunning {
		return false
	}
	return a.Health(context.Background()).Ready()
}

// Started reports whether startup has finished: every module became ready
// once. It stays true afterwards. Use it for the startup probe.
func (a *App) Started() bool {
	select {
	case <-a.running:
		return true
	default:
		return false
	}
}

func (a *App) moduleNames() []string {
	modules := a.lifecycle.Snapshot().Modules
	names := make([]string, len(modules))
	for i, m := range modules {
		names[i] = m.Name
	}
	return names
}

func (a *App) bannerInfo(startedIn time.Duration) banner.Info {
	degraded := a.Degraded()
	snapshot := a.lifecycle.Snapshot()
	modules := make([]banner.Module, len(snapshot.Modules))
	for i, m := range snapshot.Modules {
		modules[i] = banner.Module{Name: m.Name, Optional: m.Optional, Degraded: slices.Contains(degraded, m.Name)}
	}
	build := buildinfo.Read()
	return banner.Info{
		Name:        a.config.Name,
		Version:     a.config.Version,
		Environment: a.config.Environment,
		InstanceID:  a.config.InstanceID,
		Datacenter:  a.config.Datacenter,
		Addr:        a.config.Addr,
		GoVersion:   build.GoVersion,
		Commit:      build.ShortCommit(),
		Modules:     modules,
		StartedIn:   startedIn,
	}
}

// Recover turns a panic in the current goroutine into an error. Defer it at
// the top of every goroutine a module starts, with a named error result:
//
//	go func() (err error) {
//		defer Recover(&err)
//		return w.consume(ctx)
//	}()
//
// A panic becomes an *Error with CodePanic wrapping ErrPanic; the stack is
// kept in Error.Stack (never in Error()) and logged by App when the error
// reaches it, e.g. returned from Start. Without a panic, err is unchanged.
//
// App already recovers panics in Validate, Init, Start and Stop; a panic in
// another goroutine cannot be recovered by App and kills the process, so
// such goroutines must use Recover (or Safe).
func Recover(err *error) {
	if r := recover(); r != nil && err != nil {
		*err = apperr.NewPanicError("", "", r, debug.Stack())
	}
}

// Safe wraps fn so that a panic in it is returned as an error (see Recover).
// It fits errgroup and similar APIs:
//
//	g, ctx := errgroup.WithContext(ctx)
//	g.Go(Safe(func() error { return w.consume(ctx) }))
//	ready()
//	return g.Wait()
func Safe(fn func() error) func() error {
	return func() (err error) {
		defer Recover(&err)
		return fn()
	}
}
