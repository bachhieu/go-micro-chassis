// Package lifecycle is the engine of an app: it registers the modules, runs
// them (Start, Wait, Stop) and reports their health. It owns the state of
// the app and of each module; App.Run calls its steps.
package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/bachhieu/go-micro-chassis/app/apperr"
	"github.com/bachhieu/go-micro-chassis/app/health"
	"github.com/bachhieu/go-micro-chassis/app/internal/metrics"
)

var (
	// ErrExitedUnexpectedly is the cause when Start of a module returns nil
	// after ready while the app is still running.
	ErrExitedUnexpectedly = errors.New("exited unexpectedly")
	// errStartupDeadline is the cause when the whole startup took longer
	// than Config.TotalStartupTimeout.
	errStartupDeadline = fmt.Errorf("%w: app startup deadline passed", apperr.ErrStartupTimeout)
	// errInterrupted marks a startup step aborted because shutdown was
	// requested.
	errInterrupted = errors.New("startup interrupted")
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

// Lifecycle runs the modules of one app, once. Register them, then call
// Begin, Start, Wait and Stop from one goroutine, in this order. The other
// methods are safe to call from any goroutine.
type Lifecycle struct {
	cfg     Config
	metrics *metrics.Metrics
	checks  *health.Checker // checks of the running modules

	mu       sync.Mutex
	state    State              // guarded by mu
	cancel   context.CancelFunc // guarded by mu: stops the app; nil before Begin
	err      error              // guarded by mu: result of Stop
	modules  []*module          // guarded by mu until Begin, then fixed
	degraded []string           // guarded by mu: optional modules that have failed

	exits chan *module // modules whose Start has returned
}

// New returns a Lifecycle without modules.
func New(cfg Config) *Lifecycle {
	return &Lifecycle{
		cfg:     cfg,
		metrics: metrics.New(),
		checks:  health.NewChecker(cfg.HealthTimeout, cfg.HealthCacheTTL),
	}
}

// Register adds modules, in order. The failure of an optional module only
// degrades the app. Register is atomic: if a module is invalid or
// duplicated, none of the call is registered. It fails once the app runs.
func (l *Lifecycle) Register(optional bool, modules ...Module) error {
	if err := l.register(optional, modules); err != nil {
		l.metrics.CountRegistrationError(err)
		return &apperr.Error{Phase: apperr.PhaseRegister, Code: apperr.CodeRegisterFailed, Cause: err}
	}
	return nil
}

func (l *Lifecycle) register(optional bool, modules []Module) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.state != StateCreated {
		return apperr.ErrRegistrationClosed
	}

	names := make(map[string]bool, len(l.modules)+len(modules))
	for _, m := range l.modules {
		names[m.name] = true
	}
	added := make([]*module, len(modules))
	for i, impl := range modules {
		if impl == nil {
			return fmt.Errorf("%w: module at index %d is nil", apperr.ErrInvalidModule, i)
		}
		name := impl.Name()
		if name == "" || strings.TrimSpace(name) != name {
			return fmt.Errorf("%w: module at index %d: name %q is empty or has surrounding whitespace", apperr.ErrInvalidModule, i, name)
		}
		if names[name] {
			return fmt.Errorf("%w: %q", apperr.ErrDuplicateModule, name)
		}
		names[name] = true
		added[i] = newModule(impl, name, optional)
	}
	l.modules = append(l.modules, added...)
	return nil
}

// Health is App.Health, which documents it.
func (l *Lifecycle) Health(ctx context.Context) health.Report {
	l.mu.Lock()
	state, degraded := l.state, slices.Clone(l.degraded)
	l.mu.Unlock()

	switch state {
	case StateCreated, StateInitializing, StateStarting:
		return health.Report{Status: health.StatusStarting, Checks: []health.Result{}}
	case StateStopping:
		return health.Report{Status: health.StatusDraining, Checks: []health.Result{}}
	case StateRunning:
	default:
		return health.Report{Status: health.StatusUnhealthy, Checks: []health.Result{}}
	}

	results := slices.Clone(l.checks.Run(ctx))
	// A module that failed while running still has its check: report it once.
	results = slices.DeleteFunc(results, func(r health.Result) bool { return slices.Contains(degraded, r.Name) })
	for _, name := range degraded {
		results = append(results, health.Result{Name: name, Status: health.StatusUnhealthy, Optional: true})
	}
	l.metrics.RecordHealth(ctx, results)
	return health.Aggregate(results)
}

func (l *Lifecycle) addCheck(m *module) {
	l.checks.Add(m.name, m.optional, m.impl.Check)
}

// State returns the state of the app.
func (l *Lifecycle) State() State {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.state
}

func (l *Lifecycle) setState(s State) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.state = s
}

// Err returns what Stop returned, nil before.
func (l *Lifecycle) Err() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.err
}

// Degraded returns the names of the optional modules that have failed.
func (l *Lifecycle) Degraded() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.degraded)
}

// Snapshot describes the modules, in registration order. No module is up
// unless the app runs.
func (l *Lifecycle) Snapshot() metrics.Snapshot {
	l.mu.Lock()
	defer l.mu.Unlock()
	modules := make([]metrics.Module, len(l.modules))
	for i, m := range l.modules {
		modules[i] = metrics.Module{
			Name:     m.name,
			Category: m.impl.Category(),
			Optional: m.optional,
			Up:       l.state == StateRunning && !slices.Contains(l.degraded, m.name),
			State:    string(m.state),
		}
	}
	return metrics.Snapshot{Modules: modules, Degraded: len(l.degraded)}
}

// Addrs returns the listen address of every module that has one, by module
// name: the transports.
func (l *Lifecycle) Addrs() map[string]string {
	l.mu.Lock()
	defer l.mu.Unlock()
	addrs := map[string]string{}
	for _, m := range l.modules {
		if t, ok := m.impl.(interface{ Addr() string }); ok {
			addrs[m.name] = t.Addr()
		}
	}
	return addrs
}
