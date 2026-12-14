package app

import (
	"context"
	"errors"
	"testing"
	"time"
)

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
			a := newTestApp(WithStartupTimeout(time.Minute), WithTotalStartupTimeout(50*time.Millisecond))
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
			var appErr *Error
			if !errors.As(err, &appErr) || appErr.Module != "slow" || appErr.Code != CodeTimeout || !errors.Is(err, ErrStartupTimeout) {
				t.Fatalf("Run = %v, want TIMEOUT of slow", err)
			}
			if a.State() != StateFailed {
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
	waitFor(t, "running", func() bool { return a.State() == StateRunning })
	if !a.Ready() || !a.Live() {
		t.Fatalf("running: Ready = %v, Live = %v; want true, true", a.Ready(), a.Live())
	}

	// Hold Stop to look at the probes during shutdown.
	db.stopHang = true
	go func() { _ = a.Shutdown(context.Background()) }()
	waitFor(t, "stopping", func() bool { return a.State() == StateStopping })
	if a.Ready() || !a.Live() {
		t.Fatalf("stopping: Ready = %v, Live = %v; want false, true", a.Ready(), a.Live())
	}
	db.unblock()

	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if a.Ready() || a.Live() || a.State() != StateStopped {
		t.Fatalf("stopped: Ready = %v, Live = %v, state = %v", a.Ready(), a.Live(), a.State())
	}
}
