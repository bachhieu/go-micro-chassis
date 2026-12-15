package chassistest_test

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/app/apperr"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/logger"
)

func TestMain(m *testing.M) { chassistest.VerifyTestMain(m) }

func newApp(t *testing.T, opts ...app.Option) *app.App {
	t.Helper()
	return app.New(append([]app.Option{app.WithLogger(logger.Nop()), app.WithBanner(false)}, opts...)...)
}

func TestStartRunsAppAndStopShutsItDown(t *testing.T) {
	t.Parallel()

	rec := chassistest.NewRecorder()
	db := chassistest.NewFakeModule("db", chassistest.WithRecorder(rec))
	cache := chassistest.NewFakeModule("cache", chassistest.WithRecorder(rec),
		chassistest.WithInitError(errors.New("redis down")))
	http := chassistest.NewFakeModule("http", chassistest.WithRecorder(rec))

	a := newApp(t)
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

func TestStartErrorRollsBack(t *testing.T) {
	t.Parallel()

	rec := chassistest.NewRecorder()
	a := newApp(t)
	_ = a.Register(
		chassistest.NewFakeModule("db", chassistest.WithRecorder(rec)),
		chassistest.NewFakeModule("cache", chassistest.WithRecorder(rec)),
		chassistest.NewFakeModule("http", chassistest.WithRecorder(rec),
			chassistest.WithStartError(errors.New("address in use"))),
	)

	err := a.Run(context.Background())
	if !errors.Is(err, &apperr.Error{Module: "http", Phase: apperr.PhaseStart}) {
		t.Fatalf("Run = %v, want a start error of http", err)
	}
	// Every initialized module is stopped, the failed one included.
	chassistest.AssertStopOrder(t, rec, "http", "cache", "db")
}

func TestCrashAndHealth(t *testing.T) {
	t.Parallel()

	db := chassistest.NewFakeModule("db")
	a := newApp(t, app.WithHealthCacheTTL(0))
	_ = a.Register(db)
	stop := chassistest.Start(t, a)

	db.SetHealthError(errors.New("connection lost"))
	if a.Ready() {
		t.Error("Ready = true with a failing required check")
	}
	db.SetHealthError(nil)

	db.Crash(errors.New("connection reset"))
	<-a.Done() // the crash stops the app on its own
	if err := stop(); !errors.Is(err, &apperr.Error{Module: "db", Code: apperr.CodeRuntimeFailed}) {
		t.Errorf("Run = %v, want a runtime failure of db", err)
	}
}

func TestInitDelayHitsStartupTimeout(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		db := chassistest.NewFakeModule("db", chassistest.WithInitDelay(time.Minute))
		a := newApp(t, app.WithStartupTimeout(time.Second))
		_ = a.Register(db)

		err := a.Run(context.Background())
		if !errors.Is(err, apperr.ErrStartupTimeout) {
			t.Fatalf("Run = %v, want startup timeout", err)
		}
	})
}

func TestPanicsAreRecovered(t *testing.T) {
	t.Parallel()

	a := newApp(t)
	_ = a.Register(chassistest.NewFakeModule("db", chassistest.WithInitPanic("boom")))
	if err := a.Run(context.Background()); !errors.Is(err, apperr.ErrPanic) {
		t.Fatalf("Run = %v, want a panic error", err)
	}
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
