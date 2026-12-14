package logger

import (
	"context"
	"log/slog"
)

type ctxKey struct{}

// WithAttrs returns a copy of ctx carrying extra log attributes. Every record
// logged with that context (slog.InfoContext(ctx, …)) gets them. args are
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

// contextHandler adds the attributes stored by WithAttrs to each record.
type contextHandler struct {
	next slog.Handler
}

func (h *contextHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h *contextHandler) Handle(ctx context.Context, r slog.Record) error {
	if attrs := attrsFrom(ctx); len(attrs) > 0 {
		r = r.Clone()
		r.AddAttrs(attrs...)
	}
	return h.next.Handle(ctx, r) //nolint:wrapcheck // handler chain passes errors through unchanged
}

func (h *contextHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &contextHandler{next: h.next.WithAttrs(attrs)}
}

func (h *contextHandler) WithGroup(name string) slog.Handler {
	return &contextHandler{next: h.next.WithGroup(name)}
}
