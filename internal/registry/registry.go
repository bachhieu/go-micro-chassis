// Package registry keeps the ordered set of modules registered with an app.
//
// Order of registration is the lifecycle order: modules are initialized and
// started in the order they were added and stopped in reverse (ADR 0003).
// The registry rejects duplicate names and any registration after it has been
// sealed, which the app does when it starts running.
package registry

import (
	"errors"
	"fmt"
	"strings"
	"sync"
)

// Sentinel errors returned by Add. Callers match them with errors.Is.
var (
	// ErrDuplicateModule is returned when a module name is already registered,
	// or appears twice in the same call.
	ErrDuplicateModule = errors.New("duplicate module")

	// ErrRegistrationClosed is returned when Add is called after Seal.
	ErrRegistrationClosed = errors.New("registration closed")

	// ErrInvalidModule is returned for a nil module or an invalid name.
	ErrInvalidModule = errors.New("invalid module")
)

// Named is the part of a module the registry needs.
type Named interface {
	Name() string
}

// Criticality says what happens to the app when a module fails.
type Criticality int

const (
	// Required modules fail the whole app when they fail.
	Required Criticality = iota
	// Optional modules only degrade the app when they fail.
	Optional
)

// String returns "required" or "optional".
func (c Criticality) String() string {
	switch c {
	case Required:
		return "required"
	case Optional:
		return "optional"
	default:
		return fmt.Sprintf("criticality(%d)", int(c))
	}
}

// Entry is a registered module with its criticality.
type Entry[M Named] struct {
	Module      M
	Criticality Criticality
}

// Registry is an ordered, concurrency-safe set of uniquely named modules.
// The zero value is ready to use.
type Registry[M Named] struct {
	mu      sync.Mutex
	entries []Entry[M]
	names   map[string]struct{}
	sealed  bool
}

// Add registers modules with the given criticality, in order.
//
// Add is atomic: if any module is invalid or duplicated, none of the modules in
// the call are registered.
func (r *Registry[M]) Add(c Criticality, modules ...M) error {
	if c != Required && c != Optional {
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
		r.entries = append(r.entries, Entry[M]{Module: m, Criticality: c})
	}
	return nil
}

// Seal closes the registry. Every later Add returns ErrRegistrationClosed.
// Seal is idempotent.
func (r *Registry[M]) Seal() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sealed = true
}

// Sealed reports whether Seal has been called.
func (r *Registry[M]) Sealed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sealed
}

// Entries returns a copy of the registered entries in registration order.
func (r *Registry[M]) Entries() []Entry[M] {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Entry[M], len(r.entries))
	copy(out, r.entries)
	return out
}

// Len returns the number of registered modules.
func (r *Registry[M]) Len() int {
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
