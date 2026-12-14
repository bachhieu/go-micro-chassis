package app

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/bachhieu/go-micro-chassis/core/chassiserr"
)

// goroutineModule starts a background goroutine guarded by chassiserr.Safe that panics
// after the module is ready.
type goroutineModule struct {
	stop  chan struct{}
	panic chan struct{}
}

func (m *goroutineModule) Name() string               { return "consumer" }
func (m *goroutineModule) Init(context.Context) error { return nil }

func (m *goroutineModule) Start(_ context.Context, ready func()) error {
	errc := make(chan error, 1)
	go func() {
		errc <- chassiserr.Safe(func() error {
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

func TestGoroutinePanicStopsAppWithStack(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer
	app := New(WithLogger(slog.New(slog.NewTextHandler(&logs, nil))))
	m := &goroutineModule{stop: make(chan struct{}), panic: make(chan struct{})}
	_ = app.Register(m)

	done := runApp(context.Background(), app)
	waitRunning(t, app)
	close(m.panic)

	err := result(t, done)
	e := aggregate(t, err, 1).Errors[0]
	if e.Module != "consumer" || e.Code != chassiserr.CodeRuntimeFailed {
		t.Errorf("error = %+v", e)
	}
	if !errors.Is(err, &chassiserr.Error{Code: chassiserr.CodePanic}) || !strings.Contains(err.Error(), "bad message") {
		t.Errorf("panic not in error chain: %v", err)
	}
	if !strings.Contains(logs.String(), "module panic stack") || !strings.Contains(logs.String(), "recover_test.go") {
		t.Errorf("stack not logged: %s", logs.String())
	}
}

func TestStackOf(t *testing.T) {
	t.Parallel()

	stack := []byte("goroutine 7")
	inner := &chassiserr.Error{Code: chassiserr.CodePanic, Stack: stack}
	tests := map[string]struct {
		err  error
		want []byte
	}{
		"nil":       {nil, nil},
		"plain":     {errors.New("x"), nil},
		"direct":    {inner, stack},
		"wrapped":   {&chassiserr.Error{Code: chassiserr.CodeRuntimeFailed, Cause: inner}, stack},
		"joined":    {errors.Join(errors.New("a"), inner), stack},
		"aggregate": {&chassiserr.AggregateError{Errors: []*chassiserr.Error{{Code: chassiserr.CodeStopFailed}, {Cause: inner}}}, stack},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := stackOf(tt.err); !bytes.Equal(got, tt.want) {
				t.Errorf("stackOf = %q, want %q", got, tt.want)
			}
		})
	}
}
