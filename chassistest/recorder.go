package chassistest

import (
	"slices"
	"strings"
	"sync"
	"testing"
)

// Lifecycle calls a Recorder records, as the prefix of each event.
const (
	EventValidate = "validate"
	EventInit     = "init"
	EventStart    = "start"
	EventReady    = "ready"
	EventStop     = "stop"
)

// Recorder records the lifecycle calls of fake modules in the order they
// happen, as "phase:module" events such as "init:db". Share one Recorder
// between the fakes of a test. It is safe for concurrent use.
type Recorder struct {
	mu     sync.Mutex
	events []string
}

// NewRecorder returns an empty Recorder.
func NewRecorder() *Recorder { return &Recorder{} }

func (r *Recorder) add(event, module string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, event+":"+module)
}

// Events returns a copy of the recorded events, in order.
func (r *Recorder) Events() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.events)
}

// Modules returns the modules that got event, in order.
func (r *Recorder) Modules(event string) []string {
	var out []string
	for _, e := range r.Events() {
		if name, ok := strings.CutPrefix(e, event+":"); ok {
			out = append(out, name)
		}
	}
	return out
}

// AssertInitOrder fails t unless the modules were initialized exactly in
// the given order.
func AssertInitOrder(t testing.TB, r *Recorder, modules ...string) {
	t.Helper()
	assertOrder(t, r, EventInit, modules)
}

// AssertStartOrder fails t unless the modules were started exactly in the
// given order.
func AssertStartOrder(t testing.TB, r *Recorder, modules ...string) {
	t.Helper()
	assertOrder(t, r, EventStart, modules)
}

// AssertStopOrder fails t unless the modules were stopped exactly in the
// given order. Use it for shutdown and for the rollback after a failed
// startup.
func AssertStopOrder(t testing.TB, r *Recorder, modules ...string) {
	t.Helper()
	assertOrder(t, r, EventStop, modules)
}

func assertOrder(t testing.TB, r *Recorder, event string, want []string) {
	t.Helper()
	if got := r.Modules(event); !slices.Equal(got, want) {
		t.Errorf("%s order = %v, want %v (events: %v)", event, got, want, r.Events())
	}
}
