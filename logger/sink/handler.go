package sink

import (
	"bytes"
	"context"
	"log/slog"
	"sync"

	oteltrace "go.opentelemetry.io/otel/trace"
)

// handler turns each record into an Entry and hands it to the queue of sink.
type handler struct {
	sink *Sink
	out  *output
	json slog.Handler // writes to out
}

// output is the buffer the JSON handlers of a sink share.
type output struct {
	mu  sync.Mutex
	buf bytes.Buffer // guarded by mu
}

func newHandler(s *Sink, addSource bool) *handler {
	out := &output{}
	// The logger has already applied its level.
	opts := &slog.HandlerOptions{Level: slog.LevelDebug, AddSource: addSource}
	return &handler{sink: s, out: out, json: slog.NewJSONHandler(&out.buf, opts)}
}

func (h *handler) Enabled(context.Context, slog.Level) bool { return true }

func (h *handler) Handle(ctx context.Context, r slog.Record) error {
	if sc := oteltrace.SpanContextFromContext(ctx); sc.IsValid() { // logger.AddSink leaves them to the sink
		r = r.Clone()
		r.AddAttrs(slog.String("trace_id", sc.TraceID().String()), slog.String("span_id", sc.SpanID().String()))
	}
	h.out.mu.Lock()
	h.out.buf.Reset()
	err := h.json.Handle(ctx, r)
	line := bytes.Clone(bytes.TrimSpace(h.out.buf.Bytes()))
	h.out.mu.Unlock()
	if err != nil {
		return err //nolint:wrapcheck // the error of the standard handler
	}
	h.sink.enqueue(Entry{Time: r.Time, Level: r.Level, Line: line}) //nolint:contextcheck // counting a dropped record needs no context
	return nil
}

func (h *handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &handler{sink: h.sink, out: h.out, json: h.json.WithAttrs(attrs)}
}

func (h *handler) WithGroup(name string) slog.Handler {
	return &handler{sink: h.sink, out: h.out, json: h.json.WithGroup(name)}
}
