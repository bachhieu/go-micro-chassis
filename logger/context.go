package logger

import (
	"context"
	"log/slog"
	"slices"
)

type ctxKey struct{}

type traceKey struct{}

type trace struct{ traceID, spanID string }

// WithTrace returns a copy of ctx carrying a trace and span ID. Every record
// logged with that context gets trace_id and span_id. Tracing middleware
// (OpenTelemetry, ...) calls it once per request; empty IDs are left out.
func WithTrace(ctx context.Context, traceID, spanID string) context.Context {
	return context.WithValue(ctx, traceKey{}, trace{traceID, spanID})
}

// TraceFrom returns the trace and span ID stored by WithTrace.
func TraceFrom(ctx context.Context) (traceID, spanID string) {
	if ctx == nil {
		return "", ""
	}
	t, _ := ctx.Value(traceKey{}).(trace)
	return t.traceID, t.spanID
}

// WithAttrs returns a copy of ctx carrying extra log attributes. Every record
// logged with that context (log.Info(ctx, …)) gets them. args are
// key-value pairs or slog.Attr values, as for slog.Logger.With. Calling
// WithAttrs again appends to the attributes already in ctx.
func WithAttrs(ctx context.Context, args ...any) context.Context {
	if len(args) == 0 {
		return ctx
	}
	added := slog.Group("", args...).Value.Group()
	prev := attrsFrom(ctx)
	all := make([]slog.Attr, 0, len(prev)+len(added))
	all = append(all, prev...)
	all = append(all, added...)
	return context.WithValue(ctx, ctxKey{}, all)
}

func attrsFrom(ctx context.Context) []slog.Attr {
	if ctx == nil {
		return nil
	}
	attrs, _ := ctx.Value(ctxKey{}).([]slog.Attr)
	return attrs
}

// contextHandler adds the trace stored by WithTrace and the attributes
// stored by WithAttrs to each record: all of them, or only those whose key
// is in keep when all is false.
type contextHandler struct {
	next slog.Handler
	all  bool
	keep []string
}

func (h *contextHandler) wants(key string) bool {
	return h.all || slices.Contains(h.keep, key)
}

func (h *contextHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h *contextHandler) Handle(ctx context.Context, r slog.Record) error {
	traceID, spanID := TraceFrom(ctx)
	attrs := attrsFrom(ctx)
	if traceID == "" && spanID == "" && len(attrs) == 0 {
		return h.next.Handle(ctx, r) //nolint:wrapcheck // handler chain passes errors through unchanged
	}
	r = r.Clone()
	if traceID != "" && h.wants("trace_id") {
		r.AddAttrs(slog.String("trace_id", traceID))
	}
	if spanID != "" && h.wants("span_id") {
		r.AddAttrs(slog.String("span_id", spanID))
	}
	for _, a := range attrs {
		if h.wants(a.Key) {
			r.AddAttrs(a)
		}
	}
	return h.next.Handle(ctx, r) //nolint:wrapcheck // handler chain passes errors through unchanged
}

func (h *contextHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &contextHandler{next: h.next.WithAttrs(attrs), all: h.all, keep: h.keep}
}

func (h *contextHandler) WithGroup(name string) slog.Handler {
	return &contextHandler{next: h.next.WithGroup(name), all: h.all, keep: h.keep}
}
