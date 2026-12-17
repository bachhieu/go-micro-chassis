package logger

import (
	"context"
	"log/slog"
	"slices"

	oteltrace "go.opentelemetry.io/otel/trace"
)

type ctxKey struct{}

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

// processKeys are the attributes of the process, the same on every record: Init
// adds chassis, app.Instance the others (SetAttrs).
var processKeys = []string{"chassis", "service", "version", "env", "instance"}

// contextHandler adds the trace and span ID of the OpenTelemetry span in the
// context, and the attributes stored by WithAttrs, to each record: all of
// them, or only those whose key is in keep when all is false. An attribute
// the record already has is not added twice: the record wins. The attributes of
// the process (processKeys) follow the same choice.
type contextHandler struct {
	next    slog.Handler
	all     bool
	keep    []string
	noTrace bool // leave trace_id and span_id out: next reads the span itself
}

func (h *contextHandler) wants(key string) bool {
	return h.all || slices.Contains(h.keep, key)
}

func (h *contextHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h *contextHandler) Handle(ctx context.Context, r slog.Record) error {
	var sc oteltrace.SpanContext
	if ctx != nil {
		sc = oteltrace.SpanContextFromContext(ctx)
	}
	attrs := attrsFrom(ctx)
	if !sc.IsValid() && len(attrs) == 0 {
		return h.next.Handle(ctx, r) //nolint:wrapcheck // handler chain passes errors through unchanged
	}
	r = r.Clone()
	if h.noTrace {
		sc = oteltrace.SpanContext{}
	}
	if sc.IsValid() {
		if h.wants("trace_id") {
			r.AddAttrs(slog.String("trace_id", sc.TraceID().String()))
		}
		if h.wants("span_id") {
			r.AddAttrs(slog.String("span_id", sc.SpanID().String()))
		}
	}
	for _, a := range attrs {
		if h.wants(a.Key) && !hasAttr(r, a.Key) {
			r.AddAttrs(a)
		}
	}
	return h.next.Handle(ctx, r) //nolint:wrapcheck // handler chain passes errors through unchanged
}

func hasAttr(r slog.Record, key string) bool {
	found := false
	r.Attrs(func(a slog.Attr) bool {
		found = a.Key == key
		return !found
	})
	return found
}

func (h *contextHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if !h.all {
		attrs = slices.DeleteFunc(slices.Clone(attrs), func(a slog.Attr) bool {
			return slices.Contains(processKeys, a.Key) && !h.wants(a.Key)
		})
	}
	return &contextHandler{next: h.next.WithAttrs(attrs), all: h.all, keep: h.keep, noTrace: h.noTrace}
}

func (h *contextHandler) WithGroup(name string) slog.Handler {
	return &contextHandler{next: h.next.WithGroup(name), all: h.all, keep: h.keep, noTrace: h.noTrace}
}
