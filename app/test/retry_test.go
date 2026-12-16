package app_test

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/app/health"
	"github.com/bachhieu/go-micro-chassis/app/internal/lifecycle"
)

// flakyModule fails Init until it has been called failures+1 times (never
// succeeds when failures < 0), then runs until Stop.
type flakyModule struct {
	failures int
	inits    atomic.Int32
	starts   atomic.Int32
	stops    atomic.Int32
	stopCh   chan struct{}
}

func newFlaky(failures int) *flakyModule {
	return &flakyModule{failures: failures, stopCh: make(chan struct{})}
}

func (m *flakyModule) Name() string                 { return "cache" }
func (*flakyModule) Category() string               { return "test" }
func (*flakyModule) Validate(context.Context) error { return nil }

func (m *flakyModule) Init(context.Context) error {
	n := int(m.inits.Add(1))
	if m.failures < 0 || n <= m.failures {
		return errors.New("connection refused")
	}
	return nil
}

func (m *flakyModule) Start(_ context.Context, ready func()) error {
	m.starts.Add(1)
	ready()
	<-m.stopCh
	return nil
}

func (m *flakyModule) Stop(context.Context) error {
	m.stops.Add(1)
	close(m.stopCh)
	return nil
}

func (m *flakyModule) Check(context.Context) error { return nil }

func TestOptionalInitIsRetriedUntilItSucceeds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := newFlaky(2)
		a := newTestApp(app.WithOptionalRetry(time.Second, 4*time.Second))
		if err := a.RegisterOptional(m); err != nil {
			t.Fatal(err)
		}
		res := runApp(context.Background(), a)
		waitRunning(t, a)
		if got := a.Degraded(); !slices.Equal(got, []string{"cache"}) {
			t.Fatalf("Degraded = %v, want [cache]", got)
		}

		time.Sleep(time.Second) // retry 1 (Init call 2) fails, next in 2s
		synctest.Wait()
		if got := m.inits.Load(); got != 2 {
			t.Fatalf("Init called %d times after 1s, want 2", got)
		}
		if len(a.Degraded()) != 1 {
			t.Fatal("recovered after a failed retry")
		}

		time.Sleep(2 * time.Second) // retry 2 (Init call 3) succeeds
		synctest.Wait()
		if got := a.Degraded(); len(got) != 0 {
			t.Fatalf("Degraded = %v after the retry succeeded, want none", got)
		}
		if m.starts.Load() != 1 {
			t.Fatalf("Start called %d times, want 1", m.starts.Load())
		}
		report := a.Health(context.Background())
		if report.Status != health.StatusHealthy || len(report.Checks) != 1 || report.Checks[0].Name != "cache" {
			t.Fatalf("Health = %+v, want healthy with the cache check", report)
		}

		if err := a.Shutdown(context.Background()); err != nil {
			t.Fatal(err)
		}
		if err := result(t, res); err != nil {
			t.Fatal(err)
		}
		if m.stops.Load() != 1 {
			t.Errorf("Stop called %d times, want 1", m.stops.Load())
		}
	})
}

func TestWithoutOptionalRetryKeepsTheModuleDegraded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := newFlaky(1)
		a := newTestApp(app.WithoutOptionalRetry())
		if err := a.RegisterOptional(m); err != nil {
			t.Fatal(err)
		}
		res := runApp(context.Background(), a)
		waitRunning(t, a)
		time.Sleep(time.Hour)
		synctest.Wait()
		if got := m.inits.Load(); got != 1 {
			t.Errorf("Init called %d times, want 1", got)
		}
		if len(a.Degraded()) != 1 {
			t.Error("module not degraded")
		}
		_ = a.Shutdown(context.Background())
		if err := result(t, res); err != nil {
			t.Fatal(err)
		}
	})
}

func TestShutdownStopsTheInitRetries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := newFlaky(-1) // never succeeds
		a := newTestApp(app.WithOptionalRetry(time.Second, time.Second))
		if err := a.RegisterOptional(m); err != nil {
			t.Fatal(err)
		}
		res := runApp(context.Background(), a)
		waitRunning(t, a)
		time.Sleep(3 * time.Second)
		synctest.Wait()
		if err := a.Shutdown(context.Background()); err != nil {
			t.Fatal(err)
		}
		if err := result(t, res); err != nil {
			t.Fatal(err)
		}
		inits := m.inits.Load()
		time.Sleep(time.Minute)
		synctest.Wait()
		if m.inits.Load() != inits {
			t.Error("Init retried after the app stopped")
		}
		if m.stops.Load() != 0 {
			t.Error("Stop called on a module whose Init never succeeded")
		}
	})
}

// brokenStart recovers in Init and then fails Start.
type brokenStart struct{ *flakyModule }

func (m brokenStart) Start(context.Context, func()) error { return errors.New("subscribe refused") }

func TestRecoveredModuleThatFailsToStartStaysDegraded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := brokenStart{newFlaky(1)}
		a := newTestApp(app.WithOptionalRetry(time.Second, time.Second))
		if err := a.RegisterOptional(m); err != nil {
			t.Fatal(err)
		}
		res := runApp(context.Background(), a)
		waitRunning(t, a)

		time.Sleep(time.Second) // the retry succeeds, Start fails
		synctest.Wait()
		if got := a.Degraded(); m.inits.Load() != 2 || !slices.Equal(got, []string{"cache"}) {
			t.Errorf("Init called %d times, Degraded = %v, want 2 and [cache]", m.inits.Load(), got)
		}
		if a.State() != lifecycle.StateRunning {
			t.Errorf("state = %s, want running", a.State())
		}

		_ = a.Shutdown(context.Background())
		if err := result(t, res); err != nil {
			t.Fatal(err)
		}
		if m.stops.Load() != 1 {
			t.Errorf("Stop called %d times, want 1: Init had succeeded", m.stops.Load())
		}
	})
}
