package app_test

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"strings"
	"testing"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/app/apperr"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// goroutineModule starts a background goroutine guarded by Safe that panics
// after the module is ready.
type goroutineModule struct {
	stop  chan struct{}
	panic chan struct{}
}

func (m *goroutineModule) Name() string                 { return "consumer" }
func (*goroutineModule) Category() string               { return "test" }
func (*goroutineModule) Validate(context.Context) error { return nil }
func (*goroutineModule) Check(context.Context) error    { return nil }
func (m *goroutineModule) Init(context.Context) error   { return nil }

func (m *goroutineModule) Start(_ context.Context, ready func()) error {
	errc := make(chan error, 1)
	go func() {
		errc <- app.Safe(func() error {
			<-m.panic
			panic("bad message")
		})()
	}()
	ready()
	select {
	case err := <-errc:
		return err
	case <-m.stop:
		return nil
	}
}

func (m *goroutineModule) Stop(context.Context) error {
	select {
	case <-m.stop:
	default:
		close(m.stop)
	}
	return nil
}

// Not parallel: it replaces the logger of the process.
func TestGoroutinePanicStopsAppWithStack(t *testing.T) {
	svc := newTestApp(app.WithName("orders"))
	logs := captureLogs(t)
	m := &goroutineModule{stop: make(chan struct{}), panic: make(chan struct{})}
	_ = svc.Register(m)

	done := runApp(context.Background(), svc)
	waitRunning(t, svc)
	close(m.panic)

	err := result(t, done)
	e := aggregate(t, err, 1).Errors[0]
	if e.Module != "consumer" || e.Code != apperr.CodeRuntimeFailed {
		t.Errorf("error = %+v", e)
	}
	if !errors.Is(err, &apperr.Error{Code: apperr.CodePanic}) || !strings.Contains(err.Error(), "bad message") {
		t.Errorf("panic not in error chain: %v", err)
	}
	if !strings.Contains(logs.String(), "service=orders") {
		t.Errorf("records without the service: %s", logs.String())
	}
	if !strings.Contains(logs.String(), "module panic stack") || !strings.Contains(logs.String(), "recover_test.go") {
		t.Errorf("stack not logged: %s", logs.String())
	}
}

// captureLogs returns what the process logs until the test ends.
func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	prev := slog.Default()
	t.Cleanup(func() { slog.SetDefault(prev) })
	var logs bytes.Buffer
	logger.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	return &logs
}

func TestRecover(t *testing.T) {
	t.Parallel()

	run := func(fn func() error) (err error) {
		defer app.Recover(&err)
		return fn()
	}

	t.Run("panic with value", func(t *testing.T) {
		t.Parallel()
		err := run(func() error { panic("nil map write") })
		var ce *apperr.Error
		if !errors.As(err, &ce) || ce.Code != apperr.CodePanic || len(ce.Stack) == 0 {
			t.Fatalf("err = %#v", err)
		}
		if !errors.Is(err, apperr.ErrPanic) || !strings.Contains(err.Error(), "nil map write") {
			t.Errorf("err = %v", err)
		}
		if strings.Contains(err.Error(), "goroutine") {
			t.Errorf("stack in message: %q", err.Error())
		}
	})

	t.Run("panic with error", func(t *testing.T) {
		t.Parallel()
		err := run(func() error { panic(fs.ErrClosed) })
		if !errors.Is(err, fs.ErrClosed) || !errors.Is(err, &apperr.Error{Code: apperr.CodePanic}) {
			t.Errorf("err = %v", err)
		}
	})

	t.Run("no panic keeps the result", func(t *testing.T) {
		t.Parallel()
		want := errors.New("plain")
		if err := run(func() error { return want }); err != want { //nolint:errorlint // identity check
			t.Errorf("err = %v, want %v", err, want)
		}
		if err := run(func() error { return nil }); err != nil {
			t.Errorf("err = %v, want nil", err)
		}
	})

	t.Run("nil pointer still recovers", func(t *testing.T) {
		t.Parallel()
		func() {
			defer app.Recover(nil)
			panic("swallowed")
		}()
	})
}

func TestSafe(t *testing.T) {
	t.Parallel()

	if err := app.Safe(func() error { panic("boom") })(); !errors.Is(err, apperr.ErrPanic) {
		t.Errorf("Safe panic = %v", err)
	}
	want := errors.New("x")
	if err := app.Safe(func() error { return want })(); !errors.Is(err, want) {
		t.Errorf("Safe error = %v", err)
	}
}
