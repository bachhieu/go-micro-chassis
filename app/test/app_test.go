package app_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	_ "unsafe" // for go:linkname

	"go.uber.org/goleak"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/app/apperr"
	"github.com/bachhieu/go-micro-chassis/app/health"
	"github.com/bachhieu/go-micro-chassis/app/internal/lifecycle"
)

func TestMain(m *testing.M) { goleak.VerifyTestMain(m) }

// recorder collects lifecycle calls in order.
type recorder struct {
	mu      sync.Mutex
	events  []string
	changed chan struct{} // closed and replaced on every add
}

func (r *recorder) add(format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, fmt.Sprintf(format, args...))
	if r.changed != nil {
		close(r.changed)
		r.changed = nil
	}
}

// wait blocks until event is recorded.
func (r *recorder) wait(event string) {
	for {
		r.mu.Lock()
		if slices.Contains(r.events, event) {
			r.mu.Unlock()
			return
		}
		if r.changed == nil {
			r.changed = make(chan struct{})
		}
		ch := r.changed
		r.mu.Unlock()
		<-ch
	}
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

func (f *fakeModule) Name() string              { return f.name }
func (*fakeModule) Category() string            { return "test" }
func (*fakeModule) Check(context.Context) error { return nil }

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

// instance is the variable of package app that holds the App of the process.
//
//go:linkname instance github.com/bachhieu/go-micro-chassis/app.instance
var instance struct {
	mu  sync.Mutex
	app *app.App
}

var newAppMu sync.Mutex

// newTestApp returns an App of its own: an App runs once, and app.Instance
// always returns the same one, so it forgets the previous App first. It has no
// drain delay, unless opts set one.
func newTestApp(opts ...app.Option) *app.App {
	newAppMu.Lock()
	defer newAppMu.Unlock()
	instance.mu.Lock()
	instance.app = nil
	instance.mu.Unlock()
	return app.Instance(append([]app.Option{app.WithDrainDelay(0)}, opts...)...)
}

// runApp starts Run in a goroutine and returns a channel with its result.
func runApp(ctx context.Context, a *app.App) <-chan error {
	out := make(chan error, 1)
	go func() { out <- a.Run(ctx) }()
	return out
}

// waitRunning blocks until every module of a is ready.
func waitRunning(t *testing.T, a *app.App) {
	t.Helper()
	select {
	case <-a.Running():
	case <-a.Done():
		t.Fatalf("app did not start: %v", a.Err())
	}
}

// result returns the result of Run; go test -timeout bounds the wait.
func result(t *testing.T, ch <-chan error) error {
	t.Helper()
	return <-ch
}

// aggregate asserts err is an *AggregateError with n errors.
func aggregate(t *testing.T, err error, n int) *apperr.AggregateError {
	t.Helper()
	var agg *apperr.AggregateError
	if !errors.As(err, &agg) {
		t.Fatalf("err = %v (%T), want *AggregateError", err, err)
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
	svc := newTestApp(app.WithName("svc"))
	if err := svc.Register(newFake(t, rec, "a"), newFake(t, rec, "b")); err != nil {
		t.Fatal(err)
	}
	if err := svc.RegisterOptional(newFake(t, rec, "c")); err != nil {
		t.Fatal(err)
	}
	if svc.State() != lifecycle.StateCreated {
		t.Fatalf("state = %v", svc.State())
	}

	done := runApp(context.Background(), svc)
	waitRunning(t, svc)
	if svc.Err() != nil {
		t.Error("Err() before Done is not nil")
	}

	if err := svc.Shutdown(context.Background()); err != nil {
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
	if svc.State() != lifecycle.StateStopped || svc.Err() != nil || len(svc.Degraded()) != 0 {
		t.Errorf("state = %v, err = %v, degraded = %v", svc.State(), svc.Err(), svc.Degraded())
	}
	select {
	case <-svc.Done():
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
	svc := newTestApp()
	_ = svc.Register(m)

	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), key{}, "v"))
	done := runApp(ctx, svc)
	waitRunning(t, svc)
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
		wantPhase apperr.Phase
		wantCode  apperr.Code
		wantCause error
		// events after the failing step: what gets stopped
		wantStops []string
	}{
		{
			name:      "validate error stops nothing",
			setup:     func(c *fakeModule) { c.validateErr = boom },
			wantPhase: apperr.PhaseValidate, wantCode: apperr.CodeValidateFailed, wantCause: boom,
		},
		{
			name:      "init error stops initialized modules only",
			setup:     func(c *fakeModule) { c.initErr = boom },
			wantPhase: apperr.PhaseInit, wantCode: apperr.CodeInitFailed, wantCause: boom,
			wantStops: []string{"stop:b", "stop:a"},
		},
		{
			name:      "init panic",
			setup:     func(c *fakeModule) { c.initPanic = true },
			wantPhase: apperr.PhaseInit, wantCode: apperr.CodePanic, wantCause: apperr.ErrPanic,
			wantStops: []string{"stop:b", "stop:a"},
		},
		{
			name:      "init timeout",
			setup:     func(c *fakeModule) { c.initHang = true },
			timeout:   20 * time.Millisecond,
			wantPhase: apperr.PhaseInit, wantCode: apperr.CodeTimeout, wantCause: apperr.ErrStartupTimeout,
			wantStops: []string{"stop:b", "stop:a"},
		},
		{
			name:      "start error stops the failed module too",
			setup:     func(c *fakeModule) { c.start, c.startErr = startFail, boom },
			wantPhase: apperr.PhaseStart, wantCode: apperr.CodeStartFailed, wantCause: boom,
			wantStops: []string{"stop:c", "stop:b", "stop:a"},
		},
		{
			name:      "start panic",
			setup:     func(c *fakeModule) { c.start = startPanic },
			wantPhase: apperr.PhaseStart, wantCode: apperr.CodePanic, wantCause: apperr.ErrPanic,
			wantStops: []string{"stop:c", "stop:b", "stop:a"},
		},
		{
			name:      "start never ready",
			setup:     func(c *fakeModule) { c.start = startHang },
			timeout:   20 * time.Millisecond,
			wantPhase: apperr.PhaseStart, wantCode: apperr.CodeTimeout, wantCause: apperr.ErrStartupTimeout,
			wantStops: []string{"stop:c", "stop:b", "stop:a"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			rec := &recorder{}
			c := newFake(t, rec, "c")
			tt.setup(c)
			opts := []app.Option{}
			if tt.timeout > 0 {
				opts = append(opts, app.WithStartupTimeout(tt.timeout))
			}
			svc := newTestApp(opts...)
			_ = svc.Register(newFake(t, rec, "a"), newFake(t, rec, "b"), c)

			err := svc.Run(context.Background())
			e := aggregate(t, err, 1).Errors[0]
			if e.Module != "c" || e.Phase != tt.wantPhase || e.Code != tt.wantCode {
				t.Errorf("error = %+v", e)
			}
			if !errors.Is(err, tt.wantCause) {
				t.Errorf("errors.Is(err, %v) = false: %v", tt.wantCause, err)
			}
			if tt.wantCode == apperr.CodePanic && (len(e.Stack) == 0 || strings.Contains(err.Error(), "goroutine")) {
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
			if rec.has("start:a") != (tt.wantPhase == apperr.PhaseStart) {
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
	svc := newTestApp()
	_ = svc.Register(a, newFake(t, rec, "b"), c)

	err := svc.Run(context.Background())
	e := aggregate(t, err, 1).Errors[0]
	if e.Module != "c" || len(e.Rollback) != 1 {
		t.Fatalf("error = %+v", e)
	}
	if !errors.Is(err, initErr) || !errors.Is(err, stopErr) || !errors.Is(err, &apperr.Error{Module: "a", Phase: apperr.PhaseStop}) {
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
			svc := newTestApp()
			_ = svc.Register(newFake(t, rec, "a"))
			_ = svc.RegisterOptional(opt)

			done := runApp(context.Background(), svc)
			waitRunning(t, svc)
			if got := svc.Degraded(); !slices.Equal(got, []string{"opt"}) {
				t.Errorf("Degraded() = %v", got)
			}
			if err := svc.Shutdown(context.Background()); err != nil {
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
		"exited unexpectedly": {nil, lifecycle.ErrExitedUnexpectedly},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rec := &recorder{}
			b := newFake(t, rec, "b")
			svc := newTestApp()
			_ = svc.Register(newFake(t, rec, "a"), b)

			done := runApp(context.Background(), svc)
			waitRunning(t, svc)
			b.crash <- tt.crash

			err := result(t, done)
			e := aggregate(t, err, 1).Errors[0]
			if e.Module != "b" || e.Code != apperr.CodeRuntimeFailed || !errors.Is(err, tt.wantCause) {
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
	synctest.Test(t, testOptionalRuntimeFailureKeepsRunning)
}

func testOptionalRuntimeFailureKeepsRunning(t *testing.T) {
	rec := &recorder{}
	opt := newFake(t, rec, "opt")
	svc := newTestApp()
	_ = svc.Register(newFake(t, rec, "a"))
	_ = svc.RegisterOptional(opt)

	done := runApp(context.Background(), svc)
	waitRunning(t, svc)
	opt.crash <- errors.New("cache down")
	synctest.Wait() // the app has handled the crash
	if got := svc.Degraded(); len(got) != 1 {
		t.Fatalf("Degraded = %v, want [opt]", got)
	}
	r := svc.Health(context.Background())
	if r.Status != health.StatusDegraded || len(r.Checks) != 2 || r.Checks[1].Name != "opt" || r.Checks[1].Status != health.StatusUnhealthy {
		t.Errorf("Health = %+v, want a healthy and opt unhealthy, once", r)
	}

	if svc.State() != lifecycle.StateRunning {
		t.Fatalf("state = %v, want running", svc.State())
	}
	if err := svc.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if err := result(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestPassiveModuleIsReady(t *testing.T) {
	t.Parallel()
	synctest.Test(t, testPassiveModuleIsReady)
}

func testPassiveModuleIsReady(t *testing.T) {
	rec := &recorder{}
	p := newFake(t, rec, "client")
	p.start = startPassive
	svc := newTestApp()
	_ = svc.Register(p, newFake(t, rec, "b"))

	done := runApp(context.Background(), svc)
	waitRunning(t, svc)
	synctest.Wait() // a passive exit must not stop the app
	if svc.State() != lifecycle.StateRunning {
		t.Fatalf("state = %v", svc.State())
	}
	_ = svc.Shutdown(context.Background())
	if err := result(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	assertEvents(t, rec,
		"validate:client", "validate:b", "init:client", "init:b",
		"start:client", "start:b", "stop:b", "stop:client")
}

func TestDrainDelay(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		rec := &recorder{}
		svc := newTestApp(app.WithDrainDelay(5 * time.Second))
		_ = svc.Register(newFake(t, rec, "api"))
		done := runApp(context.Background(), svc)
		waitRunning(t, svc)

		begin := time.Now()
		go func() { _ = svc.Shutdown(context.Background()) }()
		time.Sleep(4 * time.Second)
		if svc.Ready() || !svc.Live() || rec.has("stop:api") {
			t.Errorf("while draining: ready %v, live %v, stopped %v, want only live", svc.Ready(), svc.Live(), rec.has("stop:api"))
		}
		if err := result(t, done); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if took := time.Since(begin); took != 5*time.Second || !rec.has("stop:api") {
			t.Errorf("stopped after %s, api stopped %v", took, rec.has("stop:api"))
		}
	})
}

// TestDrainDelayIsPartOfTheShutdownTimeout: a module that hangs does not get
// more than what the drain delay leaves.
func TestDrainDelayIsPartOfTheShutdownTimeout(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		rec := &recorder{}
		m := newFake(t, rec, "api")
		m.stopHang = true
		svc := newTestApp(app.WithDrainDelay(5*time.Second), app.WithShutdownTimeout(8*time.Second))
		_ = svc.Register(m)
		done := runApp(context.Background(), svc)
		waitRunning(t, svc)

		begin := time.Now()
		_ = svc.Shutdown(context.Background())
		_ = aggregate(t, result(t, done), 1)
		if took := time.Since(begin); took != 9*time.Second { // and the grace of 1s
			t.Errorf("shutdown took %s, want 9s", took)
		}
		m.unblock()
	})
}

func TestNoDrainDelayAfterAFailure(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		rec := &recorder{}
		m := newFake(t, rec, "db")
		svc := newTestApp(app.WithDrainDelay(5 * time.Second))
		_ = svc.Register(m)
		done := runApp(context.Background(), svc)
		waitRunning(t, svc)

		begin := time.Now()
		m.crash <- errors.New("gone")
		_ = aggregate(t, result(t, done), 1)
		if took := time.Since(begin); took != 0 {
			t.Errorf("stopped after %s, want at once", took)
		}
	})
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

	svc := newTestApp(app.WithShutdownTimeout(30 * time.Millisecond))
	_ = svc.Register(a, b, c)
	_ = svc.RegisterOptional(opt)

	done := runApp(context.Background(), svc)
	waitRunning(t, svc)
	_ = svc.Shutdown(context.Background())

	agg := aggregate(t, result(t, done), 3)
	want := []struct {
		module string
		code   apperr.Code
	}{{"c", apperr.CodeTimeout}, {"b", apperr.CodePanic}, {"a", apperr.CodeStopFailed}}
	for i, w := range want {
		if e := agg.Errors[i]; e.Module != w.module || e.Code != w.code || e.Phase != apperr.PhaseStop {
			t.Errorf("error %d = %+v, want %s %s", i, e, w.module, w.code)
		}
	}
	if !errors.Is(agg, apperr.ErrShutdownTimeout) || !errors.Is(agg, stopErr) {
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
	svc := newTestApp(app.WithStartupTimeout(time.Minute))
	_ = svc.Register(newFake(t, rec, "a"), slow, newFake(t, rec, "never"))

	done := runApp(context.Background(), svc)
	rec.wait("start:slow")

	if err := svc.Shutdown(context.Background()); err != nil {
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
	svc := newTestApp(app.WithStartupTimeout(time.Minute))
	_ = svc.Register(newFake(t, rec, "a"), slow)

	ctx, cancel := context.WithCancel(context.Background())
	done := runApp(ctx, svc)
	rec.wait("init:slow")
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
	svc := newTestApp()
	_ = svc.Register(newFake(t, rec, "a"))

	if err := svc.Shutdown(context.Background()); !errors.Is(err, apperr.ErrNotRunning) {
		t.Errorf("Shutdown before Run = %v, want ErrNotRunning", err)
	}

	done := runApp(context.Background(), svc)
	waitRunning(t, svc)
	if err := svc.Run(context.Background()); !errors.Is(err, apperr.ErrAlreadyRunning) {
		t.Errorf("second Run = %v, want ErrAlreadyRunning", err)
	}
	err := svc.Register(newFake(t, rec, "late"))
	if !errors.Is(err, apperr.ErrRegistrationClosed) || !errors.Is(err, &apperr.Error{Phase: apperr.PhaseRegister}) {
		t.Errorf("Register after Run = %v", err)
	}

	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			if err := svc.Shutdown(context.Background()); err != nil {
				t.Errorf("concurrent Shutdown = %v", err)
			}
		})
	}
	wg.Wait()
	if err := result(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if err := svc.Run(context.Background()); !errors.Is(err, apperr.ErrAlreadyRunning) {
		t.Errorf("Run after stop = %v, want ErrAlreadyRunning", err)
	}
	if err := svc.Shutdown(context.Background()); err != nil {
		t.Errorf("Shutdown after stop = %v", err)
	}
}

func TestShutdownWaitBoundedByCallerContext(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	hang := newFake(t, rec, "hang")
	hang.stopHang = true
	svc := newTestApp(app.WithShutdownTimeout(time.Minute))
	_ = svc.Register(hang)

	done := runApp(context.Background(), svc)
	waitRunning(t, svc)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := svc.Shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Shutdown = %v, want DeadlineExceeded", err)
	}
	if svc.State() != lifecycle.StateStopping {
		t.Errorf("state = %v, want stopping", svc.State())
	}
	hang.unblock() // let Stop return
	if err := result(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestRegisterErrors(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	svc := newTestApp()
	_ = svc.Register(newFake(t, rec, "a"))
	err := svc.RegisterOptional(newFake(t, rec, "a"))
	if !errors.Is(err, apperr.ErrDuplicateModule) || !errors.Is(err, &apperr.Error{Code: apperr.CodeRegisterFailed}) {
		t.Errorf("duplicate = %v", err)
	}
	if err := svc.Register(nil); !errors.Is(err, apperr.ErrInvalidModule) {
		t.Errorf("nil module = %v", err)
	}
}

func TestStateString(t *testing.T) {
	t.Parallel()

	want := []string{"created", "initializing", "starting", "running", "stopping", "stopped"}
	for i, w := range want {
		if got := lifecycle.State(i).String(); got != w {
			t.Errorf("State(%d) = %q, want %q", i, got, w)
		}
	}
	if got := lifecycle.State(42).String(); got != "state(42)" {
		t.Errorf("unknown state = %q", got)
	}
}

func TestTotalStartupTimeout(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		optional bool
		hang     func(f *fakeModule)
	}{
		"required module hangs in Start": {hang: func(f *fakeModule) { f.start = startHang }},
		"optional module hangs in Init":  {optional: true, hang: func(f *fakeModule) { f.initHang = true }},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rec := &recorder{}
			db := newFake(t, rec, "db")
			slow := newFake(t, rec, "slow")
			tt.hang(slow)

			// Per-module timeout is long: only the total limit can fire.
			a := newTestApp(app.WithStartupTimeout(time.Minute), app.WithTotalStartupTimeout(50*time.Millisecond))
			if err := a.Register(db); err != nil {
				t.Fatal(err)
			}
			register := a.Register
			if tt.optional {
				register = a.RegisterOptional
			}
			if err := register(slow); err != nil {
				t.Fatal(err)
			}

			err := a.Run(context.Background())
			var appErr *apperr.Error
			if !errors.As(err, &appErr) || appErr.Module != "slow" || appErr.Code != apperr.CodeTimeout || !errors.Is(err, apperr.ErrStartupTimeout) {
				t.Fatalf("Run = %v, want TIMEOUT of slow", err)
			}
			if a.State() != lifecycle.StateFailed {
				t.Errorf("state = %v, want failed", a.State())
			}
			if len(a.Degraded()) != 0 {
				t.Errorf("degraded = %v, want none: the total limit is fatal", a.Degraded())
			}
		})
	}
}

func TestReadyLive(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	db := newFake(t, rec, "db")
	a := newTestApp()
	if err := a.Register(db); err != nil {
		t.Fatal(err)
	}
	if a.Ready() || !a.Live() {
		t.Fatalf("created: Ready = %v, Live = %v; want false, true", a.Ready(), a.Live())
	}

	done := runApp(context.Background(), a)
	waitRunning(t, a)
	if !a.Ready() || !a.Live() {
		t.Fatalf("running: Ready = %v, Live = %v; want true, true", a.Ready(), a.Live())
	}

	// Hold Stop to look at the probes during shutdown.
	db.stopHang = true
	go func() { _ = a.Shutdown(context.Background()) }()
	rec.wait("stop:db") // Stop runs once the app is stopping
	if a.Ready() || !a.Live() {
		t.Fatalf("stopping: Ready = %v, Live = %v; want false, true", a.Ready(), a.Live())
	}
	db.unblock()

	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if a.Ready() || a.Live() || a.State() != lifecycle.StateStopped {
		t.Fatalf("stopped: Ready = %v, Live = %v, state = %v", a.Ready(), a.Live(), a.State())
	}
}

// checkModule is a module whose health check result can be changed.
type checkModule struct {
	*fakeModule
	err atomic.Pointer[error]
}

func (m *checkModule) Check(context.Context) error {
	if p := m.err.Load(); p != nil {
		return *p
	}
	return nil
}

func TestHealth(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	db := &checkModule{fakeModule: newFake(t, rec, "db")}
	cache := &checkModule{fakeModule: newFake(t, rec, "cache")}
	broken := newFake(t, rec, "broken")
	broken.initErr = errors.New("no connection")

	a := newTestApp(app.WithHealthCacheTTL(0))
	if err := a.Register(db); err != nil {
		t.Fatal(err)
	}
	if err := a.RegisterOptional(cache, broken); err != nil {
		t.Fatal(err)
	}
	if got := a.Health(context.Background()).Status; got != health.StatusStarting || a.Started() {
		t.Fatalf("before Run: status %s, started %v", got, a.Started())
	}

	done := runApp(context.Background(), a)
	waitRunning(t, a)
	if !a.Started() {
		t.Error("Started = false while running")
	}

	// broken failed Init: reported as a failing optional check.
	r := a.Health(context.Background())
	if r.Status != health.StatusDegraded || !a.Ready() || len(r.Checks) != 3 {
		t.Fatalf("degraded app: %+v ready=%v", r, a.Ready())
	}

	boom := errors.New("db down")
	db.err.Store(&boom)
	if r := a.Health(context.Background()); r.Status != health.StatusUnhealthy || a.Ready() {
		t.Fatalf("required check fails: %+v ready=%v", r, a.Ready())
	}
	if !a.Live() {
		t.Error("Live = false while unhealthy: liveness must not follow checks")
	}
	db.err.Store(nil)

	db.stopHang = true
	go func() { _ = a.Shutdown(context.Background()) }()
	rec.wait("stop:db") // Stop runs once the app is stopping
	if r := a.Health(context.Background()); r.Status != health.StatusDraining || !a.Started() {
		t.Errorf("stopping: %+v started=%v", r, a.Started())
	}
	db.unblock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if r := a.Health(context.Background()); r.Status != health.StatusUnhealthy {
		t.Errorf("stopped: %+v", r)
	}
}
