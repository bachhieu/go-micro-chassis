package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bachhieu/go-micro-chassis/core/chassiserr"
)

// recorder collects lifecycle calls in order.
type recorder struct {
	mu     sync.Mutex
	events []string
}

func (r *recorder) add(format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, fmt.Sprintf(format, args...))
}

func (r *recorder) list() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.events)
}

func (r *recorder) has(event string) bool {
	return slices.Contains(r.list(), event)
}

// start modes of fakeModule.
const (
	startServe   = ""        // ready, then block until Stop, crash or ctx
	startPassive = "passive" // return nil without calling ready
	startFail    = "fail"    // return startErr before ready
	startPanic   = "panic"   // panic before ready
	startHang    = "hang"    // never ready; return when ctx is cancelled
)

type fakeModule struct {
	name string
	rec  *recorder

	validateErr error
	initErr     error
	initPanic   bool
	initHang    bool // block, ignoring ctx, until the test ends
	start       string
	startErr    error
	stopErr     error
	stopPanic   bool
	stopHang    bool // block, ignoring ctx, until the test ends

	ctxKey   any
	gotValue any

	stopCh      chan struct{}
	stopOnce    sync.Once
	crash       chan error
	release     chan struct{}
	releaseOnce sync.Once
}

// unblock releases a hanging Init or Stop.
func (f *fakeModule) unblock() { f.releaseOnce.Do(func() { close(f.release) }) }

func newFake(t *testing.T, rec *recorder, name string) *fakeModule {
	t.Helper()
	f := &fakeModule{
		name:    name,
		rec:     rec,
		stopCh:  make(chan struct{}),
		crash:   make(chan error, 1),
		release: make(chan struct{}),
	}
	t.Cleanup(f.unblock)
	return f
}

func (f *fakeModule) Name() string { return f.name }

func (f *fakeModule) Validate(context.Context) error {
	f.rec.add("validate:%s", f.name)
	return f.validateErr
}

func (f *fakeModule) Init(ctx context.Context) error {
	f.rec.add("init:%s", f.name)
	if f.ctxKey != nil {
		f.gotValue = ctx.Value(f.ctxKey)
	}
	if f.initPanic {
		panic("init exploded")
	}
	if f.initHang {
		<-f.release
	}
	return f.initErr
}

func (f *fakeModule) Start(ctx context.Context, ready func()) error {
	f.rec.add("start:%s", f.name)
	switch f.start {
	case startPassive:
		return nil
	case startFail:
		return f.startErr
	case startPanic:
		panic("start exploded")
	case startHang:
		<-ctx.Done()
		return ctx.Err()
	}
	ready()
	ready() // safe to call twice
	select {
	case <-f.stopCh:
		return nil
	case err := <-f.crash:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (f *fakeModule) Stop(context.Context) error {
	f.rec.add("stop:%s", f.name)
	if f.stopPanic {
		panic("stop exploded")
	}
	if f.stopHang {
		<-f.release
	}
	f.stopOnce.Do(func() { close(f.stopCh) })
	return f.stopErr
}

func newTestApp(opts ...Option) *App {
	return New(append([]Option{WithLogger(slog.New(slog.DiscardHandler))}, opts...)...)
}

// runApp starts Run in a goroutine and returns a channel with its result.
func runApp(ctx context.Context, a *App) <-chan error {
	out := make(chan error, 1)
	go func() { out <- a.Run(ctx) }()
	return out
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func waitRunning(t *testing.T, a *App) {
	t.Helper()
	waitFor(t, "state running", func() bool { return a.State() == StateRunning })
}

func result(t *testing.T, ch <-chan error) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return")
		return nil
	}
}

// aggregate asserts err is an *chassiserr.AggregateError with n errors.
func aggregate(t *testing.T, err error, n int) *chassiserr.AggregateError {
	t.Helper()
	var agg *chassiserr.AggregateError
	if !errors.As(err, &agg) {
		t.Fatalf("err = %v (%T), want *chassiserr.AggregateError", err, err)
	}
	if len(agg.Errors) != n {
		t.Fatalf("got %d errors, want %d: %v", len(agg.Errors), n, agg)
	}
	return agg
}

func assertEvents(t *testing.T, rec *recorder, want ...string) {
	t.Helper()
	if got := rec.list(); !slices.Equal(got, want) {
		t.Errorf("events =\n  %v\nwant\n  %v", got, want)
	}
}

func TestRunOrderAndShutdown(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	app := newTestApp(WithName("svc"))
	if err := app.Register(newFake(t, rec, "a"), newFake(t, rec, "b")); err != nil {
		t.Fatal(err)
	}
	if err := app.RegisterOptional(newFake(t, rec, "c")); err != nil {
		t.Fatal(err)
	}
	if app.State() != StateCreated {
		t.Fatalf("state = %v", app.State())
	}

	done := runApp(context.Background(), app)
	waitRunning(t, app)
	if app.Err() != nil {
		t.Error("Err() before Done is not nil")
	}

	if err := app.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if err := result(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	assertEvents(t, rec,
		"validate:a", "validate:b", "validate:c",
		"init:a", "init:b", "init:c",
		"start:a", "start:b", "start:c",
		"stop:c", "stop:b", "stop:a",
	)
	if app.State() != StateStopped || app.Err() != nil || len(app.Degraded()) != 0 {
		t.Errorf("state = %v, err = %v, degraded = %v", app.State(), app.Err(), app.Degraded())
	}
	select {
	case <-app.Done():
	default:
		t.Error("Done not closed")
	}
}

func TestCancelContextStopsApp(t *testing.T) {
	t.Parallel()

	type key struct{}
	rec := &recorder{}
	m := newFake(t, rec, "a")
	m.ctxKey = key{}
	app := newTestApp()
	_ = app.Register(m)

	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), key{}, "v"))
	done := runApp(ctx, app)
	waitRunning(t, app)
	cancel()

	// The module context is not cancelled with ctx, so Start returns only
	// because of Stop and there is no error.
	if err := result(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if m.gotValue != "v" {
		t.Errorf("module ctx value = %v, want v", m.gotValue)
	}
}

func TestRequiredStartupFailures(t *testing.T) {
	t.Parallel()

	boom := errors.New("boom")
	tests := []struct {
		name      string
		setup     func(c *fakeModule)
		timeout   time.Duration
		wantPhase chassiserr.Phase
		wantCode  chassiserr.Code
		wantCause error
		// events after the failing step: what gets stopped
		wantStops []string
	}{
		{
			name:      "validate error stops nothing",
			setup:     func(c *fakeModule) { c.validateErr = boom },
			wantPhase: chassiserr.PhaseValidate, wantCode: chassiserr.CodeValidateFailed, wantCause: boom,
		},
		{
			name:      "init error stops initialized modules only",
			setup:     func(c *fakeModule) { c.initErr = boom },
			wantPhase: chassiserr.PhaseInit, wantCode: chassiserr.CodeInitFailed, wantCause: boom,
			wantStops: []string{"stop:b", "stop:a"},
		},
		{
			name:      "init panic",
			setup:     func(c *fakeModule) { c.initPanic = true },
			wantPhase: chassiserr.PhaseInit, wantCode: chassiserr.CodePanic, wantCause: chassiserr.ErrPanic,
			wantStops: []string{"stop:b", "stop:a"},
		},
		{
			name:      "init timeout",
			setup:     func(c *fakeModule) { c.initHang = true },
			timeout:   20 * time.Millisecond,
			wantPhase: chassiserr.PhaseInit, wantCode: chassiserr.CodeTimeout, wantCause: chassiserr.ErrStartupTimeout,
			wantStops: []string{"stop:b", "stop:a"},
		},
		{
			name:      "start error stops the failed module too",
			setup:     func(c *fakeModule) { c.start, c.startErr = startFail, boom },
			wantPhase: chassiserr.PhaseStart, wantCode: chassiserr.CodeStartFailed, wantCause: boom,
			wantStops: []string{"stop:c", "stop:b", "stop:a"},
		},
		{
			name:      "start panic",
			setup:     func(c *fakeModule) { c.start = startPanic },
			wantPhase: chassiserr.PhaseStart, wantCode: chassiserr.CodePanic, wantCause: chassiserr.ErrPanic,
			wantStops: []string{"stop:c", "stop:b", "stop:a"},
		},
		{
			name:      "start never ready",
			setup:     func(c *fakeModule) { c.start = startHang },
			timeout:   20 * time.Millisecond,
			wantPhase: chassiserr.PhaseStart, wantCode: chassiserr.CodeTimeout, wantCause: chassiserr.ErrStartupTimeout,
			wantStops: []string{"stop:c", "stop:b", "stop:a"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			rec := &recorder{}
			c := newFake(t, rec, "c")
			tt.setup(c)
			opts := []Option{}
			if tt.timeout > 0 {
				opts = append(opts, WithStartupTimeout(tt.timeout))
			}
			app := newTestApp(opts...)
			_ = app.Register(newFake(t, rec, "a"), newFake(t, rec, "b"), c)

			err := app.Run(context.Background())
			e := aggregate(t, err, 1).Errors[0]
			if e.Module != "c" || e.Phase != tt.wantPhase || e.Code != tt.wantCode {
				t.Errorf("error = %+v", e)
			}
			if !errors.Is(err, tt.wantCause) {
				t.Errorf("errors.Is(err, %v) = false: %v", tt.wantCause, err)
			}
			if tt.wantCode == chassiserr.CodePanic && (len(e.Stack) == 0 || strings.Contains(err.Error(), "goroutine")) {
				t.Errorf("panic stack not kept apart: stack %d bytes, message %q", len(e.Stack), err.Error())
			}

			var stops []string
			for _, ev := range rec.list() {
				if strings.HasPrefix(ev, "stop:") {
					stops = append(stops, ev)
				}
			}
			if !slices.Equal(stops, tt.wantStops) {
				t.Errorf("stops = %v, want %v", stops, tt.wantStops)
			}
			if rec.has("start:a") != (tt.wantPhase == chassiserr.PhaseStart) {
				t.Errorf("start:a called = %v in phase %s", rec.has("start:a"), tt.wantPhase)
			}
		})
	}
}

func TestRollbackErrorsAreKept(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	initErr := errors.New("init c")
	stopErr := errors.New("stop a")
	a := newFake(t, rec, "a")
	a.stopErr = stopErr
	c := newFake(t, rec, "c")
	c.initErr = initErr
	app := newTestApp()
	_ = app.Register(a, newFake(t, rec, "b"), c)

	err := app.Run(context.Background())
	e := aggregate(t, err, 1).Errors[0]
	if e.Module != "c" || len(e.Rollback) != 1 {
		t.Fatalf("error = %+v", e)
	}
	if !errors.Is(err, initErr) || !errors.Is(err, stopErr) || !errors.Is(err, &chassiserr.Error{Module: "a", Phase: chassiserr.PhaseStop}) {
		t.Errorf("cause or rollback error lost: %v", err)
	}
}

func TestOptionalModuleFailuresDegrade(t *testing.T) {
	t.Parallel()

	boom := errors.New("boom")
	tests := map[string]struct {
		setup    func(o *fakeModule)
		wantStop bool
	}{
		"validate": {func(o *fakeModule) { o.validateErr = boom }, false},
		"init":     {func(o *fakeModule) { o.initErr = boom }, false},
		"start":    {func(o *fakeModule) { o.start, o.startErr = startFail, boom }, true},
		"panic":    {func(o *fakeModule) { o.start = startPanic }, true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rec := &recorder{}
			opt := newFake(t, rec, "opt")
			tt.setup(opt)
			app := newTestApp()
			_ = app.Register(newFake(t, rec, "a"))
			_ = app.RegisterOptional(opt)

			done := runApp(context.Background(), app)
			waitRunning(t, app)
			if got := app.Degraded(); !slices.Equal(got, []string{"opt"}) {
				t.Errorf("Degraded() = %v", got)
			}
			if err := app.Shutdown(context.Background()); err != nil {
				t.Fatalf("Shutdown: %v", err)
			}
			if err := result(t, done); err != nil {
				t.Fatalf("Run: %v", err)
			}
			if rec.has("stop:opt") != tt.wantStop {
				t.Errorf("stop:opt called = %v, want %v", rec.has("stop:opt"), tt.wantStop)
			}
		})
	}
}

func TestRuntimeFailure(t *testing.T) {
	t.Parallel()

	boom := errors.New("connection lost")
	tests := map[string]struct {
		crash     error
		wantCause error
	}{
		"error":               {boom, boom},
		"exited unexpectedly": {nil, errExitedUnexpectedly},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rec := &recorder{}
			b := newFake(t, rec, "b")
			app := newTestApp()
			_ = app.Register(newFake(t, rec, "a"), b)

			done := runApp(context.Background(), app)
			waitRunning(t, app)
			b.crash <- tt.crash

			err := result(t, done)
			e := aggregate(t, err, 1).Errors[0]
			if e.Module != "b" || e.Code != chassiserr.CodeRuntimeFailed || !errors.Is(err, tt.wantCause) {
				t.Errorf("error = %+v", e)
			}
			if !rec.has("stop:a") || !rec.has("stop:b") {
				t.Errorf("modules not stopped: %v", rec.list())
			}
		})
	}
}

func TestOptionalRuntimeFailureKeepsRunning(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	opt := newFake(t, rec, "opt")
	app := newTestApp()
	_ = app.Register(newFake(t, rec, "a"))
	_ = app.RegisterOptional(opt)

	done := runApp(context.Background(), app)
	waitRunning(t, app)
	opt.crash <- errors.New("cache down")
	waitFor(t, "degraded", func() bool { return len(app.Degraded()) == 1 })

	if app.State() != StateRunning {
		t.Fatalf("state = %v, want running", app.State())
	}
	if err := app.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if err := result(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestPassiveModuleIsReady(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	p := newFake(t, rec, "client")
	p.start = startPassive
	app := newTestApp()
	_ = app.Register(p, newFake(t, rec, "b"))

	done := runApp(context.Background(), app)
	waitRunning(t, app)
	time.Sleep(10 * time.Millisecond) // a passive exit must not stop the app
	if app.State() != StateRunning {
		t.Fatalf("state = %v", app.State())
	}
	_ = app.Shutdown(context.Background())
	if err := result(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	assertEvents(t, rec,
		"validate:client", "validate:b", "init:client", "init:b",
		"start:client", "start:b", "stop:b", "stop:client")
}

func TestStopFailures(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	stopErr := errors.New("flush failed")
	a := newFake(t, rec, "a")
	a.stopErr = stopErr
	b := newFake(t, rec, "b")
	b.stopPanic = true
	c := newFake(t, rec, "c")
	c.stopHang = true
	opt := newFake(t, rec, "opt")
	opt.stopErr = errors.New("ignored")

	app := newTestApp(WithShutdownTimeout(30 * time.Millisecond))
	_ = app.Register(a, b, c)
	_ = app.RegisterOptional(opt)

	done := runApp(context.Background(), app)
	waitRunning(t, app)
	_ = app.Shutdown(context.Background())

	agg := aggregate(t, result(t, done), 3)
	want := []struct {
		module string
		code   chassiserr.Code
	}{{"c", chassiserr.CodeTimeout}, {"b", chassiserr.CodePanic}, {"a", chassiserr.CodeStopFailed}}
	for i, w := range want {
		if e := agg.Errors[i]; e.Module != w.module || e.Code != w.code || e.Phase != chassiserr.PhaseStop {
			t.Errorf("error %d = %+v, want %s %s", i, e, w.module, w.code)
		}
	}
	if !errors.Is(agg, chassiserr.ErrShutdownTimeout) || !errors.Is(agg, stopErr) {
		t.Errorf("causes lost: %v", agg)
	}
	if agg.HasModule("opt") {
		t.Error("optional stop failure reported")
	}
	assertEvents(t, rec,
		"validate:a", "validate:b", "validate:c", "validate:opt",
		"init:a", "init:b", "init:c", "init:opt",
		"start:a", "start:b", "start:c", "start:opt",
		"stop:opt", "stop:c", "stop:b", "stop:a")
}

func TestShutdownDuringStartup(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	slow := newFake(t, rec, "slow")
	slow.start = startHang
	app := newTestApp(WithStartupTimeout(time.Minute))
	_ = app.Register(newFake(t, rec, "a"), slow, newFake(t, rec, "never"))

	done := runApp(context.Background(), app)
	waitFor(t, "slow starting", func() bool { return rec.has("start:slow") })

	if err := app.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if err := result(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if rec.has("start:never") {
		t.Error("module started after shutdown was requested")
	}
	for _, m := range []string{"stop:never", "stop:slow", "stop:a"} {
		if !rec.has(m) {
			t.Errorf("%s not called: %v", m, rec.list())
		}
	}
}

func TestCancelDuringInit(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	slow := newFake(t, rec, "slow")
	slow.initHang = true
	app := newTestApp(WithStartupTimeout(time.Minute))
	_ = app.Register(newFake(t, rec, "a"), slow)

	ctx, cancel := context.WithCancel(context.Background())
	done := runApp(ctx, app)
	waitFor(t, "slow init", func() bool { return rec.has("init:slow") })
	cancel()

	if err := result(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !rec.has("stop:a") || rec.has("stop:slow") || rec.has("start:a") {
		t.Errorf("events = %v", rec.list())
	}
}

func TestRunAndShutdownMisuse(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	app := newTestApp()
	_ = app.Register(newFake(t, rec, "a"))

	if err := app.Shutdown(context.Background()); !errors.Is(err, chassiserr.ErrNotRunning) {
		t.Errorf("Shutdown before Run = %v, want chassiserr.ErrNotRunning", err)
	}

	done := runApp(context.Background(), app)
	waitRunning(t, app)
	if err := app.Run(context.Background()); !errors.Is(err, chassiserr.ErrAlreadyRunning) {
		t.Errorf("second Run = %v, want chassiserr.ErrAlreadyRunning", err)
	}
	err := app.Register(newFake(t, rec, "late"))
	if !errors.Is(err, chassiserr.ErrRegistrationClosed) || !errors.Is(err, &chassiserr.Error{Phase: chassiserr.PhaseRegister}) {
		t.Errorf("Register after Run = %v", err)
	}

	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			if err := app.Shutdown(context.Background()); err != nil {
				t.Errorf("concurrent Shutdown = %v", err)
			}
		})
	}
	wg.Wait()
	if err := result(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if err := app.Run(context.Background()); !errors.Is(err, chassiserr.ErrAlreadyRunning) {
		t.Errorf("Run after stop = %v, want chassiserr.ErrAlreadyRunning", err)
	}
	if err := app.Shutdown(context.Background()); err != nil {
		t.Errorf("Shutdown after stop = %v", err)
	}
}

func TestShutdownWaitBoundedByCallerContext(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	hang := newFake(t, rec, "hang")
	hang.stopHang = true
	app := newTestApp(WithShutdownTimeout(time.Minute))
	_ = app.Register(hang)

	done := runApp(context.Background(), app)
	waitRunning(t, app)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := app.Shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Shutdown = %v, want DeadlineExceeded", err)
	}
	if app.State() != StateStopping {
		t.Errorf("state = %v, want stopping", app.State())
	}
	hang.unblock() // let Stop return
	if err := result(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestRegisterErrors(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	app := newTestApp()
	_ = app.Register(newFake(t, rec, "a"))
	err := app.RegisterOptional(newFake(t, rec, "a"))
	if !errors.Is(err, chassiserr.ErrDuplicateModule) || !errors.Is(err, &chassiserr.Error{Code: chassiserr.CodeRegisterFailed}) {
		t.Errorf("duplicate = %v", err)
	}
	if err := app.Register(nil); !errors.Is(err, chassiserr.ErrInvalidModule) {
		t.Errorf("nil module = %v", err)
	}
}

func TestStateString(t *testing.T) {
	t.Parallel()

	want := []string{"created", "initializing", "starting", "running", "stopping", "stopped"}
	for i, w := range want {
		if got := State(i).String(); got != w {
			t.Errorf("State(%d) = %q, want %q", i, got, w)
		}
	}
	if got := State(42).String(); got != "state(42)" {
		t.Errorf("unknown state = %q", got)
	}
}

func TestOptionsIgnoreInvalidValues(t *testing.T) {
	t.Parallel()

	a := New(WithStartupTimeout(0), WithShutdownTimeout(-1), WithLogger(nil), WithVersion("1.2.3"))
	if a.startupTimeout != DefaultStartupTimeout || a.shutdownTimeout != DefaultShutdownTimeout || a.log == nil || a.info.Version != "1.2.3" {
		t.Errorf("app = %+v", a)
	}
}
