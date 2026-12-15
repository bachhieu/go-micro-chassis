package app

import (
	"errors"
	"io/fs"
	"strings"
	"testing"

	"github.com/bachhieu/go-micro-chassis/app/apperr"
)

func TestRecover(t *testing.T) {
	t.Parallel()

	run := func(fn func() error) (err error) {
		defer Recover(&err)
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
			defer Recover(nil)
			panic("swallowed")
		}()
	})
}

func TestSafe(t *testing.T) {
	t.Parallel()

	if err := Safe(func() error { panic("boom") })(); !errors.Is(err, apperr.ErrPanic) {
		t.Errorf("Safe panic = %v", err)
	}
	want := errors.New("x")
	if err := Safe(func() error { return want })(); !errors.Is(err, want) {
		t.Errorf("Safe error = %v", err)
	}
}
