package app

import (
	"errors"
	"fmt"
	"strings"
	"sync"
)

// named is the part of a module the registry needs.
type named interface {
	Name() string
}

// criticality says what happens to the app when a module fails.
type criticality int

const (
	// Required modules fail the whole app when they fail.
	required criticality = iota
	// Optional modules only degrade the app when they fail.
	optional
)

// String returns "required" or "optional".
func (c criticality) String() string {
	switch c {
	case required:
		return "required"
	case optional:
		return "optional"
	default:
		return fmt.Sprintf("criticality(%d)", int(c))
	}
}

// entry is a registered module with its criticality.
type entry[M named] struct {
	Module      M
	criticality criticality
}

// registry is an ordered, concurrency-safe set of uniquely named modules.
// The zero value is ready to use.
type registry[M named] struct {
	mu      sync.Mutex
	entries []entry[M]
	names   map[string]struct{}
	sealed  bool
}

// Add registers modules with the given criticality, in order.
//
// Add is atomic: if any module is invalid or duplicated, none of the modules in
// the call are registered.
func (r *registry[M]) Add(c criticality, modules ...M) error {
	if c != required && c != optional {
		return fmt.Errorf("%w: unknown %s", ErrInvalidModule, c)
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if r.sealed {
		return ErrRegistrationClosed
	}

	batch := make(map[string]struct{}, len(modules))
	for i, m := range modules {
		if any(m) == nil {
			return fmt.Errorf("%w: module at index %d is nil", ErrInvalidModule, i)
		}
		name := m.Name()
		if err := validateName(name); err != nil {
			return fmt.Errorf("%w: module at index %d: %w", ErrInvalidModule, i, err)
		}
		if _, ok := r.names[name]; ok {
			return fmt.Errorf("%w: %q is already registered", ErrDuplicateModule, name)
		}
		if _, ok := batch[name]; ok {
			return fmt.Errorf("%w: %q appears more than once", ErrDuplicateModule, name)
		}
		batch[name] = struct{}{}
	}

	if r.names == nil {
		r.names = make(map[string]struct{}, len(modules))
	}
	for _, m := range modules {
		r.names[m.Name()] = struct{}{}
		r.entries = append(r.entries, entry[M]{Module: m, criticality: c})
	}
	return nil
}

// Seal closes the registry. Every later Add returns ErrRegistrationClosed.
// Seal is idempotent.
func (r *registry[M]) Seal() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sealed = true
}

// Sealed reports whether Seal has been called.
func (r *registry[M]) Sealed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sealed
}

// Entries returns a copy of the registered entries in registration order.
func (r *registry[M]) Entries() []entry[M] {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]entry[M], len(r.entries))
	copy(out, r.entries)
	return out
}

// Len returns the number of registered modules.
func (r *registry[M]) Len() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.entries)
}

func validateName(name string) error {
	switch {
	case name == "":
		return errors.New("name is empty")
	case strings.TrimSpace(name) != name:
		return fmt.Errorf("name %q has leading or trailing whitespace", name)
	default:
		return nil
	}
}
