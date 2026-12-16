package chassistest

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/bachhieu/go-micro-chassis/app"
)

// FakeModule is a module whose behavior is set by options: errors, delays
// and panics in each phase, a health check result, a runtime crash. It
// implements app.Module, app.Validator and app.HealthChecker, and records
// its calls in the Recorder given with WithRecorder.
//
// By default every phase succeeds and Start blocks, after ready, until
// Stop, Crash or the cancellation of its context.
type FakeModule struct {
	name string
	rec  *Recorder

	validateErr error
	initErr     error
	initDelay   time.Duration
	initPanic   any
	startErr    error
	startPanic  any
	passive     bool
	stopErr     error
	stopDelay   time.Duration

	mu        sync.Mutex
	calls     map[string]int
	healthErr error

	stopOnce sync.Once
	stopped  chan struct{}
	crash    chan error
}

var (
	_ app.Module        = (*FakeModule)(nil)
	_ app.Validator     = (*FakeModule)(nil)
	_ app.HealthChecker = (*FakeModule)(nil)
)

// FakeOption configures a FakeModule.
type FakeOption func(*FakeModule)

// WithRecorder records the calls of the module in r.
func WithRecorder(r *Recorder) FakeOption { return func(f *FakeModule) { f.rec = r } }

// WithValidateError makes Validate return err.
func WithValidateError(err error) FakeOption { return func(f *FakeModule) { f.validateErr = err } }

// WithInitError makes Init return err.
func WithInitError(err error) FakeOption { return func(f *FakeModule) { f.initErr = err } }

// WithInitDelay makes Init take d, or less if its context ends first.
func WithInitDelay(d time.Duration) FakeOption { return func(f *FakeModule) { f.initDelay = d } }

// WithInitPanic makes Init panic with v.
func WithInitPanic(v any) FakeOption { return func(f *FakeModule) { f.initPanic = v } }

// WithStartError makes Start return err before calling ready.
func WithStartError(err error) FakeOption { return func(f *FakeModule) { f.startErr = err } }

// WithStartPanic makes Start panic with v before calling ready.
func WithStartPanic(v any) FakeOption { return func(f *FakeModule) { f.startPanic = v } }

// WithPassive makes Start return nil at once without calling ready, like a
// module with no background work.
func WithPassive() FakeOption { return func(f *FakeModule) { f.passive = true } }

// WithStopError makes Stop return err.
func WithStopError(err error) FakeOption { return func(f *FakeModule) { f.stopErr = err } }

// WithStopDelay makes Stop take d, or less if its context ends first.
func WithStopDelay(d time.Duration) FakeOption { return func(f *FakeModule) { f.stopDelay = d } }

// WithHealthError makes Check return err until SetHealthError changes it.
func WithHealthError(err error) FakeOption { return func(f *FakeModule) { f.healthErr = err } }

// NewFakeModule returns a FakeModule named name.
func NewFakeModule(name string, opts ...FakeOption) *FakeModule {
	f := &FakeModule{
		name:    name,
		calls:   map[string]int{},
		stopped: make(chan struct{}),
		crash:   make(chan error, 1),
	}
	for _, opt := range opts {
		opt(f)
	}
	return f
}

func (f *FakeModule) record(event string) {
	f.mu.Lock()
	f.calls[event]++
	f.mu.Unlock()
	f.rec.add(event, f.name)
}

// Name returns the module name.
func (f *FakeModule) Name() string { return f.name }

// Category returns "fake".
func (*FakeModule) Category() string { return "fake" }

// Validate records the call and returns the WithValidateError error.
func (f *FakeModule) Validate(context.Context) error {
	f.record(EventValidate)
	return f.validateErr
}

// Init records the call, waits for the WithInitDelay delay, then panics or
// returns as configured.
func (f *FakeModule) Init(ctx context.Context) error {
	f.record(EventInit)
	if err := sleep(ctx, f.initDelay); err != nil {
		return err
	}
	if f.initPanic != nil {
		panic(f.initPanic)
	}
	return f.initErr
}

// Start records the call, then fails, panics or returns as configured, or
// calls ready and blocks until Stop, Crash or the end of ctx.
func (f *FakeModule) Start(ctx context.Context, ready func()) error {
	f.record(EventStart)
	switch {
	case f.startPanic != nil:
		panic(f.startPanic)
	case f.startErr != nil:
		return f.startErr
	case f.passive:
		return nil
	}
	ready()
	f.record(EventReady)
	select {
	case <-f.stopped:
		return nil
	case err := <-f.crash:
		return err
	case <-ctx.Done():
		return fmt.Errorf("fake module %q: %w", f.name, ctx.Err())
	}
}

// Stop records the call, waits for the WithStopDelay delay, ends Start and
// returns the WithStopError error.
func (f *FakeModule) Stop(ctx context.Context) error {
	f.record(EventStop)
	err := sleep(ctx, f.stopDelay)
	f.stopOnce.Do(func() { close(f.stopped) })
	if err != nil {
		return err
	}
	return f.stopErr
}

// Check returns the health error set by WithHealthError or SetHealthError.
func (f *FakeModule) Check(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.healthErr
}

// SetHealthError changes what Check returns; nil means healthy.
func (f *FakeModule) SetHealthError(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.healthErr = err
}

// Crash makes a running Start return err, as a runtime failure. Only the
// first call has an effect.
func (f *FakeModule) Crash(err error) {
	select {
	case f.crash <- err:
	default:
	}
}

// InitCalled reports whether Init was called.
func (f *FakeModule) InitCalled() bool { return f.CallCount(EventInit) > 0 }

// StartCalled reports whether Start was called.
func (f *FakeModule) StartCalled() bool { return f.CallCount(EventStart) > 0 }

// StopCalled reports whether Stop was called.
func (f *FakeModule) StopCalled() bool { return f.CallCount(EventStop) > 0 }

// StopCallCount returns how many times Stop was called.
func (f *FakeModule) StopCallCount() int { return f.CallCount(EventStop) }

// CallCount returns how many times event (EventInit, EventStop, ...)
// happened.
func (f *FakeModule) CallCount(event string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[event]
}

// sleep waits for d or the end of ctx.
func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("fake module: %w", ctx.Err())
	}
}
