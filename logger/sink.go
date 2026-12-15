package logger

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
)

// ErrNotChassisLogger is returned by AddSink for a logger that New, NewSlog
// or Init did not build, such as slog's builtin default before Init.
var ErrNotChassisLogger = errors.New("logger: not built by logger.New or logger.Init")

// AddSink makes l, and every logger derived from it with With or
// WithGroup, before or after the call, also send its records to sink, such
// as the OpenTelemetry log bridge. sink gets the records the console would
// get, after the same steps:
//
//   - the console level (Config.Level) and sampling (Config.Sampling);
//   - the context attributes (WithAttrs: request_id, ...), all of them, but
//     not trace_id and span_id: a sink reads the span from the context;
//   - the redaction of Config.RedactKeys, also on With attributes and
//     groups.
//
// The returned function removes the sink. It fails with ErrNotChassisLogger
// when l was not built by this package.
func AddSink(l *slog.Logger, sink slog.Handler) (remove func(), err error) {
	root, ok := l.Handler().(*rootHandler)
	if !ok {
		return nil, ErrNotChassisLogger
	}
	wrapped := &contextHandler{next: &redactHandler{next: sink, r: root.sinks.redact}, all: true, noTrace: true}
	return root.sinks.add(wrapped), nil
}

// rootHandler is the handler of the loggers New builds: it keeps the sinks
// reachable from any logger derived from them.
type rootHandler struct {
	next  slog.Handler
	sinks *sinkSet
}

func (h *rootHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h *rootHandler) Handle(ctx context.Context, r slog.Record) error {
	return h.next.Handle(ctx, r) //nolint:wrapcheck // handler chain passes errors through unchanged
}

func (h *rootHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &rootHandler{next: h.next.WithAttrs(attrs), sinks: h.sinks}
}

func (h *rootHandler) WithGroup(name string) slog.Handler {
	return &rootHandler{next: h.next.WithGroup(name), sinks: h.sinks}
}

// sinkSet holds the sinks of one logger. Adding or removing one makes a new
// snapshot, so Handle reads them without a lock.
type sinkSet struct {
	level  slog.Leveler
	redact redactor

	mu     sync.Mutex // serializes add and remove
	nextID int        // guarded by mu
	snap   atomic.Pointer[sinkSnap]
}

type sinkSnap struct {
	version uint64
	ids     []int
	sinks   []slog.Handler
}

func newSinkSet(level slog.Leveler, r redactor) *sinkSet {
	s := &sinkSet{level: level, redact: r}
	s.snap.Store(&sinkSnap{})
	return s
}

func (s *sinkSet) add(h slog.Handler) (remove func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.nextID
	s.nextID++
	old := s.snap.Load()
	s.snap.Store(&sinkSnap{
		version: old.version + 1,
		ids:     append(slices.Clone(old.ids), id),
		sinks:   append(slices.Clone(old.sinks), h),
	})
	var once sync.Once
	return func() { once.Do(func() { s.remove(id) }) }
}

func (s *sinkSet) remove(id int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.snap.Load()
	i := slices.Index(old.ids, id)
	if i < 0 {
		return
	}
	s.snap.Store(&sinkSnap{
		version: old.version + 1,
		ids:     slices.Delete(slices.Clone(old.ids), i, i+1),
		sinks:   slices.Delete(slices.Clone(old.sinks), i, i+1),
	})
}

// sinkHandler is the branch of the handler chain that feeds the sinks. A
// logger derived with With or WithGroup keeps those calls in ops and applies
// them to the sinks of the current snapshot, cached until it changes.
type sinkHandler struct {
	set   *sinkSet
	ops   []handlerOp
	cache atomic.Pointer[sinkCache]
}

// handlerOp is one WithAttrs (attrs) or WithGroup (group) call.
type handlerOp struct {
	attrs []slog.Attr
	group string
}

type sinkCache struct {
	version uint64
	sinks   []slog.Handler
}

func (h *sinkHandler) Enabled(_ context.Context, level slog.Level) bool {
	return level >= h.set.level.Level() && len(h.set.snap.Load().sinks) > 0
}

func (h *sinkHandler) Handle(ctx context.Context, r slog.Record) error {
	var errs []error
	for _, s := range h.handlers() {
		if s.Enabled(ctx, r.Level) {
			if err := s.Handle(ctx, r.Clone()); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// handlers returns the sinks of the current snapshot with ops applied.
func (h *sinkHandler) handlers() []slog.Handler {
	snap := h.set.snap.Load()
	if len(h.ops) == 0 {
		return snap.sinks
	}
	if c := h.cache.Load(); c != nil && c.version == snap.version {
		return c.sinks
	}
	sinks := make([]slog.Handler, len(snap.sinks))
	for i, s := range snap.sinks {
		for _, op := range h.ops {
			if op.group != "" {
				s = s.WithGroup(op.group)
			} else {
				s = s.WithAttrs(op.attrs)
			}
		}
		sinks[i] = s
	}
	h.cache.Store(&sinkCache{version: snap.version, sinks: sinks})
	return sinks
}

func (h *sinkHandler) with(op handlerOp) *sinkHandler {
	return &sinkHandler{set: h.set, ops: append(slices.Clip(h.ops), op)}
}

func (h *sinkHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}
	return h.with(handlerOp{attrs: attrs})
}

func (h *sinkHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	return h.with(handlerOp{group: name})
}
