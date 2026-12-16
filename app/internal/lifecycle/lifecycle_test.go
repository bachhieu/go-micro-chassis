package lifecycle

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/bachhieu/go-micro-chassis/app/apperr"
)

// mod is a module that does nothing.
type mod string

func (m mod) Name() string                      { return string(m) }
func (mod) Category() string                    { return "test" }
func (mod) Validate(context.Context) error      { return nil }
func (mod) Check(context.Context) error         { return nil }
func (mod) Init(context.Context) error          { return nil }
func (mod) Start(context.Context, func()) error { return nil }
func (mod) Stop(context.Context) error          { return nil }

func newLifecycle() *Lifecycle {
	return New(DefaultConfig())
}

func names(l *Lifecycle) []string {
	var out []string
	for _, m := range l.Snapshot().Modules {
		out = append(out, m.Name)
	}
	return out
}

func TestRegisterKeepsOrder(t *testing.T) {
	t.Parallel()

	l := newLifecycle()
	if err := errors.Join(l.Register(false, mod("config"), mod("logger")), l.Register(true, mod("cache")), l.Register(false, mod("http")), l.Register(false)); err != nil {
		t.Fatal(err)
	}
	if got, want := names(l), []string{"config", "logger", "cache", "http"}; !slices.Equal(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
	for _, m := range l.Snapshot().Modules {
		if m.Optional != (m.Name == "cache") {
			t.Errorf("%s optional = %v", m.Name, m.Optional)
		}
	}
}

func TestRegisterRejects(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		optional bool
		add      []Module
		want     error
	}{
		"registered already":             {false, []Module{mod("db")}, apperr.ErrDuplicateModule},
		"registered already as required": {true, []Module{mod("db")}, apperr.ErrDuplicateModule},
		"twice in one call":              {false, []Module{mod("a"), mod("b"), mod("a")}, apperr.ErrDuplicateModule},
		"empty name":                     {false, []Module{mod("")}, apperr.ErrInvalidModule},
		"whitespace around the name":     {false, []Module{mod(" x")}, apperr.ErrInvalidModule},
		"nil module":                     {false, []Module{mod("ok"), nil}, apperr.ErrInvalidModule},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newLifecycle()
			if err := l.Register(false, mod("db")); err != nil {
				t.Fatal(err)
			}
			if err := l.Register(tt.optional, tt.add...); !errors.Is(err, tt.want) {
				t.Fatalf("Register = %v, want %v", err, tt.want)
			}
			// Atomic: a rejected call registers nothing.
			if got := names(l); !slices.Equal(got, []string{"db"}) {
				t.Fatalf("modules after a rejected call = %v", got)
			}
		})
	}
}

func TestBeginClosesRegistration(t *testing.T) {
	t.Parallel()

	l := newLifecycle()
	if l.Cancel() {
		t.Error("Cancel before Begin = true")
	}
	if !l.Begin(func() {}) || l.Begin(func() {}) {
		t.Error("Begin must succeed once")
	}
	if err := l.Register(false, mod("late")); !errors.Is(err, apperr.ErrRegistrationClosed) {
		t.Errorf("Register after Begin = %v, want %v", err, apperr.ErrRegistrationClosed)
	}
	if got := names(l); len(got) != 0 {
		t.Errorf("modules = %v, want none", got)
	}
}

func TestConcurrentRegister(t *testing.T) {
	t.Parallel()

	const n = 50
	l := newLifecycle()
	errs := make(chan error, n*2)
	var wg sync.WaitGroup
	for i := range n {
		// Two goroutines race to register the same name; exactly one wins.
		for range 2 {
			wg.Go(func() { errs <- l.Register(false, mod(fmt.Sprintf("m-%d", i))) })
		}
	}
	wg.Wait()
	close(errs)

	failed := 0
	for err := range errs {
		if err == nil {
			continue
		}
		if !errors.Is(err, apperr.ErrDuplicateModule) {
			t.Fatalf("unexpected error: %v", err)
		}
		failed++
	}
	if failed != n || len(names(l)) != n {
		t.Fatalf("failed = %d, registered = %d, want %d each", failed, len(names(l)), n)
	}
}

func TestStackOf(t *testing.T) {
	t.Parallel()

	stack := []byte("goroutine 7")
	inner := &apperr.Error{Code: apperr.CodePanic, Stack: stack}
	tests := map[string]struct {
		err  error
		want []byte
	}{
		"nil":       {nil, nil},
		"plain":     {errors.New("x"), nil},
		"direct":    {inner, stack},
		"wrapped":   {&apperr.Error{Code: apperr.CodeRuntimeFailed, Cause: inner}, stack},
		"joined":    {errors.Join(errors.New("a"), inner), stack},
		"aggregate": {&apperr.AggregateError{Errors: []*apperr.Error{{Code: apperr.CodeStopFailed}, {Cause: inner}}}, stack},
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
