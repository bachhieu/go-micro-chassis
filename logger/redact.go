package logger

import (
	"context"
	"log/slog"
	"strings"
)

// Redacted replaces the value of a sensitive attribute.
const Redacted = "[REDACTED]"

// DefaultRedactKeys are the words that mark a key as sensitive. A key is
// redacted when its lowercased name contains any of them.
var DefaultRedactKeys = []string{
	"password",
	"passwd",
	"secret",
	"token",
	"authorization",
	"cookie",
	"api_key",
	"apikey",
	"private_key",
	"credential",
	"dsn",
}

type redactor struct {
	words []string
}

func newRedactor(extra []string) redactor {
	words := make([]string, 0, len(DefaultRedactKeys)+len(extra))
	for _, w := range append(append([]string{}, DefaultRedactKeys...), extra...) {
		if w = strings.ToLower(strings.TrimSpace(w)); w != "" {
			words = append(words, w)
		}
	}
	return redactor{words: words}
}

// replaceAttr is a slog.HandlerOptions.ReplaceAttr function.
func (r redactor) replaceAttr(_ []string, a slog.Attr) slog.Attr {
	if a.Value.Kind() == slog.KindGroup {
		return a
	}
	key := strings.ToLower(a.Key)
	for _, w := range r.words {
		if strings.Contains(key, w) {
			return slog.String(a.Key, Redacted)
		}
	}
	return a
}

// RedactHandler returns a handler that passes each record to next with the
// values of sensitive keys replaced by Redacted, as the handlers built by
// New do: DefaultRedactKeys plus extra (Config.RedactKeys), in groups too.
// Wrap with it a handler set next to the logger's own, such as a log
// exporter, so it never gets a value the logger hides.
func RedactHandler(next slog.Handler, extra []string) slog.Handler {
	return &redactHandler{next: next, r: newRedactor(extra)}
}

type redactHandler struct {
	next slog.Handler
	r    redactor
}

// redact is replaceAttr applied to a whole attribute: slog handlers call
// ReplaceAttr on each member of a group and on resolved values, so it does
// the same.
func (r redactor) redact(a slog.Attr) slog.Attr {
	a.Value = a.Value.Resolve()
	if a.Value.Kind() != slog.KindGroup {
		return r.replaceAttr(nil, a)
	}
	group := a.Value.Group()
	out := make([]slog.Attr, len(group))
	for i, m := range group {
		out[i] = r.redact(m)
	}
	return slog.Attr{Key: a.Key, Value: slog.GroupValue(out...)}
}

func (h *redactHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h *redactHandler) Handle(ctx context.Context, r slog.Record) error {
	out := slog.NewRecord(r.Time, r.Level, r.Message, r.PC)
	r.Attrs(func(a slog.Attr) bool {
		out.AddAttrs(h.r.redact(a))
		return true
	})
	return h.next.Handle(ctx, out) //nolint:wrapcheck // handler chain passes errors through unchanged
}

func (h *redactHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	out := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		out[i] = h.r.redact(a)
	}
	return &redactHandler{next: h.next.WithAttrs(out), r: h.r}
}

func (h *redactHandler) WithGroup(name string) slog.Handler {
	return &redactHandler{next: h.next.WithGroup(name), r: h.r}
}
