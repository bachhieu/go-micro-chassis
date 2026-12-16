package app

import (
	"context"
	"fmt"
	"os"
	"sync"
	"time"

	"go.opentelemetry.io/otel/metric"

	"github.com/bachhieu/go-micro-chassis/app/apperr"
	"github.com/bachhieu/go-micro-chassis/app/health"
	"github.com/bachhieu/go-micro-chassis/app/internal/banner"
	"github.com/bachhieu/go-micro-chassis/app/internal/registry"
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
