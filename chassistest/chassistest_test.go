package chassistest_test

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"testing"
	"time"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/logger"
)

func TestMain(m *testing.M) { chassistest.VerifyTestMain(m) }

func TestStartRunsAppAndStopShutsItDown(t *testing.T) {
	t.Parallel()

	rec := chassistest.NewRecorder()
	db := chassistest.NewFakeModule("db", chassistest.WithRecorder(rec))
	cache := chassistest.NewFakeModule("cache", chassistest.WithRecorder(rec),
		chassistest.WithInitError(errors.New("redis down")))
	http := chassistest.NewFakeModule("http", chassistest.WithRecorder(rec))

	a := app.Instance(app.WithDrainDelay(0))
	if err := a.Register(db); err != nil {
		t.Fatal(err)
	}
	if err := a.RegisterOptional(cache); err != nil {
		t.Fatal(err)
	}
	if err := a.Register(http); err != nil {
		t.Fatal(err)
	}

	stop := chassistest.Start(t, a)
	if !a.Ready() {
		t.Error("Ready = false after Start")
	}
	chassistest.AssertDegraded(t, a, "cache")
	if err := stop(); err != nil {
		t.Fatalf("stop: %v", err)
	}

	chassistest.AssertInitOrder(t, rec, "db", "cache", "http")
	chassistest.AssertStartOrder(t, rec, "db", "http")
	chassistest.AssertStopOrder(t, rec, "http", "db")
	if !db.StopCalled() || db.StopCallCount() != 1 || cache.StartCalled() {
		t.Errorf("calls: db stop %d, cache start %v", db.StopCallCount(), cache.StartCalled())
	}
}

func TestFakeModuleFailures(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	boom := errors.New("boom")
	noReady := func() { t.Error("ready called") }

	if err := chassistest.NewFakeModule("db", chassistest.WithStartError(boom)).Start(ctx, noReady); !errors.Is(err, boom) {
		t.Errorf("Start = %v, want boom", err)
	}

	expired, cancel := context.WithCancel(ctx)
	cancel()
	if err := chassistest.NewFakeModule("db", chassistest.WithInitDelay(time.Minute)).Init(expired); !errors.Is(err, context.Canceled) {
		t.Errorf("Init = %v, want the error of its context", err)
	}

	db := chassistest.NewFakeModule("db")
	db.SetHealthError(boom)
	if err := db.Check(ctx); !errors.Is(err, boom) {
		t.Errorf("Check = %v, want boom", err)
	}
	db.Crash(boom)
	if err := db.Start(ctx, func() {}); !errors.Is(err, boom) {
		t.Errorf("Start after Crash = %v, want boom", err)
	}

	defer func() {
		if recover() == nil {
			t.Error("Init did not panic")
		}
	}()
	_ = chassistest.NewFakeModule("db", chassistest.WithInitPanic("boom")).Init(ctx)
}

// TestLogFileGoroutineIsIgnored writes a log file: lumberjack keeps a
// goroutine for it, which VerifyTestMain must not report.
func TestLogFileGoroutineIsIgnored(t *testing.T) {
	t.Parallel()

	cfg := logger.DefaultConfig()
	cfg.File.Enabled, cfg.File.Path = true, filepath.Join(t.TempDir(), "app.log")
	l, closeFn, err := logger.New(cfg, logger.WithStdout(io.Discard))
	if err != nil {
		t.Fatal(err)
	}
	l.Info(context.Background(), "hello")
	if err := closeFn(); err != nil {
		t.Fatal(err)
	}
}

func TestFakeModuleFollowsTheContract(t *testing.T) {
	t.Parallel()
	chassistest.RunModuleContract(t, func(testing.TB) app.Module { return chassistest.NewFakeModule("db") })
	t.Run("passive", func(t *testing.T) {
		chassistest.RunModuleContract(t, func(testing.TB) app.Module {
			return chassistest.NewFakeModule("db", chassistest.WithPassive())
		})
	})
}
