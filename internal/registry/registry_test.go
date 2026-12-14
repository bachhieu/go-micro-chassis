package registry_test

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/bachhieu/go-micro-chassis/internal/registry"
)

type mod string

func (m mod) Name() string { return string(m) }

// named lets tests pass a nil interface value.
type named interface{ Name() string }

func names[M registry.Named](entries []registry.Entry[M]) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Module.Name()
	}
	return out
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestAddKeepsRegistrationOrder(t *testing.T) {
	t.Parallel()

	var r registry.Registry[mod]
	if err := r.Add(registry.Required, "config", "logger"); err != nil {
		t.Fatalf("Add required: %v", err)
	}
	if err := r.Add(registry.Optional, "cache"); err != nil {
		t.Fatalf("Add optional: %v", err)
	}
	if err := r.Add(registry.Required, "http-main"); err != nil {
		t.Fatalf("Add required: %v", err)
	}

	entries := r.Entries()
	if got, want := names(entries), []string{"config", "logger", "cache", "http-main"}; !equal(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
	wantCrit := []registry.Criticality{registry.Required, registry.Required, registry.Optional, registry.Required}
	for i, e := range entries {
		if e.Criticality != wantCrit[i] {
			t.Errorf("%s criticality = %s, want %s", e.Module, e.Criticality, wantCrit[i])
		}
	}
}

func TestAddRejects(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		existing []named
		crit     registry.Criticality
		add      []named
		wantErr  error
	}{
		{
			name:     "duplicate of registered module",
			existing: []named{mod("db")},
			add:      []named{mod("db")},
			wantErr:  registry.ErrDuplicateModule,
		},
		{
			name:     "duplicate across criticality",
			existing: []named{mod("cache")},
			crit:     registry.Optional,
			add:      []named{mod("cache")},
			wantErr:  registry.ErrDuplicateModule,
		},
		{
			name:    "duplicate within one call",
			add:     []named{mod("a"), mod("b"), mod("a")},
			wantErr: registry.ErrDuplicateModule,
		},
		{
			name:    "empty name",
			add:     []named{mod("")},
			wantErr: registry.ErrInvalidModule,
		},
		{
			name:    "name with surrounding whitespace",
			add:     []named{mod(" db")},
			wantErr: registry.ErrInvalidModule,
		},
		{
			name:    "nil module",
			add:     []named{mod("ok"), nil},
			wantErr: registry.ErrInvalidModule,
		},
		{
			name:    "unknown criticality",
			crit:    registry.Criticality(7),
			add:     []named{mod("x")},
			wantErr: registry.ErrInvalidModule,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var r registry.Registry[named]
			if err := r.Add(registry.Required, tt.existing...); err != nil {
				t.Fatalf("setup: %v", err)
			}

			err := r.Add(tt.crit, tt.add...)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Add error = %v, want %v", err, tt.wantErr)
			}
			// Atomic: a rejected call registers nothing.
			if got := r.Len(); got != len(tt.existing) {
				t.Fatalf("Len after rejected Add = %d, want %d", got, len(tt.existing))
			}
		})
	}
}

func TestSealClosesRegistration(t *testing.T) {
	t.Parallel()

	var r registry.Registry[mod]
	if err := r.Add(registry.Required, "db"); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if r.Sealed() {
		t.Fatal("Sealed() = true before Seal")
	}

	r.Seal()
	r.Seal() // idempotent

	if !r.Sealed() {
		t.Fatal("Sealed() = false after Seal")
	}
	if err := r.Add(registry.Required, "late"); !errors.Is(err, registry.ErrRegistrationClosed) {
		t.Fatalf("Add after Seal error = %v, want %v", err, registry.ErrRegistrationClosed)
	}
	if got := r.Len(); got != 1 {
		t.Fatalf("Len = %d, want 1", got)
	}
}

func TestEntriesReturnsCopy(t *testing.T) {
	t.Parallel()

	var r registry.Registry[mod]
	if err := r.Add(registry.Required, "a", "b"); err != nil {
		t.Fatalf("Add: %v", err)
	}

	entries := r.Entries()
	entries[0].Module = "mutated"

	if got := r.Entries()[0].Module; got != "a" {
		t.Fatalf("registry changed through Entries copy: first = %q", got)
	}
}

func TestEmptyCallIsNoop(t *testing.T) {
	t.Parallel()

	var r registry.Registry[mod]
	if err := r.Add(registry.Required); err != nil {
		t.Fatalf("Add with no modules: %v", err)
	}
	if got := r.Len(); got != 0 {
		t.Fatalf("Len = %d, want 0", got)
	}
}

func TestConcurrentAdd(t *testing.T) {
	t.Parallel()

	const n = 50
	var (
		r  registry.Registry[mod]
		wg sync.WaitGroup
	)
	errs := make(chan error, n*2)

	for i := range n {
		wg.Add(2)
		name := mod(fmt.Sprintf("m-%d", i))
		// Two goroutines race to register the same name; exactly one must win.
		for range 2 {
			go func() {
				defer wg.Done()
				errs <- r.Add(registry.Required, name)
			}()
		}
	}
	wg.Wait()
	close(errs)

	var ok, dup int
	for err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, registry.ErrDuplicateModule):
			dup++
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if ok != n || dup != n {
		t.Fatalf("ok = %d, dup = %d, want %d each", ok, dup, n)
	}
	if got := r.Len(); got != n {
		t.Fatalf("Len = %d, want %d", got, n)
	}
}

func TestCriticalityString(t *testing.T) {
	t.Parallel()

	tests := map[registry.Criticality]string{
		registry.Required:        "required",
		registry.Optional:        "optional",
		registry.Criticality(42): "criticality(42)",
	}
	for c, want := range tests {
		if got := c.String(); got != want {
			t.Errorf("%d.String() = %q, want %q", int(c), got, want)
		}
	}
}
