package chassistest

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/app/health"
)

// Start runs a in the background and waits until every module is ready.
// It fails t at once if startup fails. The returned stop function shuts the
// app down, as SIGTERM does in production, and returns the result of Run;
// if the test does not call it, it runs at cleanup and reports the error.
//
//	stop := chassistest.Start(t, a)
//	// ... exercise the app
//	if err := stop(); err != nil {
//		t.Fatal(err)
//	}
func Start(t testing.TB, a app.Application) (stop func() error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { result <- a.Run(ctx) }()

	var (
		once sync.Once
		err  error
	)
	shutdown := func() error {
		once.Do(func() {
			cancel()
			err = <-result
		})
		return err
	}
	var called atomic.Bool
	stop = func() error {
		called.Store(true)
		return shutdown()
	}

	select {
	case <-a.Running():
	case <-a.Done():
		t.Fatalf("app did not start: %v", shutdown())
	}
	t.Cleanup(func() {
		// The test checks the result itself when it calls stop.
		if err := shutdown(); err != nil && !called.Load() {
			t.Errorf("app stopped with error: %v", err)
		}
	})
	return stop
}

// degrader is the part of *app.App AssertDegraded needs.
type degrader interface {
	Degraded() []string
	Health(ctx context.Context) health.Report
}

// AssertDegraded fails t unless exactly the given optional modules have
// failed, in any order, and the health of a is degraded (healthy when no
// module is given).
func AssertDegraded(t testing.TB, a degrader, modules ...string) {
	t.Helper()
	got := slices.Sorted(slices.Values(a.Degraded()))
	want := slices.Sorted(slices.Values(modules))
	if !slices.Equal(got, want) {
		t.Errorf("degraded modules = %v, want %v", got, want)
	}
	wantStatus := health.StatusDegraded
	if len(modules) == 0 {
		wantStatus = health.StatusHealthy
	}
	if st := a.Health(context.Background()).Status; st != wantStatus {
		t.Errorf("health = %s, want %s", st, wantStatus)
	}
}
