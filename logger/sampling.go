package logger

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
)

// SamplingConfig keeps one record in Every for the listed messages, such as
// access logs. Records at warn level or above are always kept.
type SamplingConfig struct {
	// Messages are the record messages to sample, e.g. "http request".
	Messages []string `koanf:"messages"`
	// Every keeps one record in Every; 0 or 1 keeps all.
	Every int `koanf:"every" validate:"gte=0"`
}

func (c SamplingConfig) enabled() bool { return c.Every > 1 && len(c.Messages) > 0 }

// samplingHandler drops all but one in every n records with a sampled
// message below warn level. Handlers made by WithAttrs and WithGroup share
// the counters.
type samplingHandler struct {
	next     slog.Handler
	messages []string
	every    uint64
	counters *sync.Map // message -> *atomic.Uint64
}

func newSamplingHandler(next slog.Handler, c SamplingConfig) slog.Handler {
	if !c.enabled() {
		return next
	}
	return &samplingHandler{next: next, messages: c.Messages, every: uint64(c.Every), counters: &sync.Map{}} //nolint:gosec // Every >= 2 checked by enabled
}

func (h *samplingHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h *samplingHandler) Handle(ctx context.Context, r slog.Record) error {
	if r.Level < slog.LevelWarn && slices.Contains(h.messages, r.Message) {
		v, _ := h.counters.LoadOrStore(r.Message, new(atomic.Uint64))
		if v.(*atomic.Uint64).Add(1)%h.every != 1 {
			return nil
		}
	}
	return h.next.Handle(ctx, r) //nolint:wrapcheck // handler chain passes errors through unchanged
}

func (h *samplingHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	c := *h
	c.next = h.next.WithAttrs(attrs)
	return &c
}

func (h *samplingHandler) WithGroup(name string) slog.Handler {
	c := *h
	c.next = h.next.WithGroup(name)
	return &c
}
