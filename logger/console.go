package logger

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"os"
	"sync"
)

// ANSI escape codes used by the console format.
const (
	ansiReset  = "\x1b[0m"
	ansiDim    = "\x1b[2m"
	ansiGray   = "\x1b[90m"
	ansiBlue   = "\x1b[34m"
	ansiYellow = "\x1b[33m"
	ansiRed    = "\x1b[31m"
)

// consoleHandler writes human-friendly lines for local development:
//
//	15:04:05.000 INFO  order created order_id=1001 request_id=req-42
//
// The level is colored when color is true. Attributes are formatted by an
// inner slog.TextHandler, so groups, quoting, source and ReplaceAttr (redaction)
// behave exactly as in the text format.
type consoleHandler struct {
	inner slog.Handler
	color bool
	out   io.Writer
	// shared by every handler derived with WithAttrs/WithGroup
	mu  *sync.Mutex
	buf *bytes.Buffer
}

func newConsoleHandler(out io.Writer, color bool, opts *slog.HandlerOptions) *consoleHandler {
	buf := &bytes.Buffer{}
	innerOpts := *opts
	replace := opts.ReplaceAttr
	innerOpts.ReplaceAttr = func(groups []string, a slog.Attr) slog.Attr {
		if len(groups) == 0 {
			switch a.Key {
			case slog.TimeKey, slog.LevelKey, slog.MessageKey:
				return slog.Attr{} // written by consoleHandler itself
			}
		}
		if replace != nil {
			return replace(groups, a)
		}
		return a
	}
	return &consoleHandler{
		inner: slog.NewTextHandler(buf, &innerOpts),
		color: color,
		out:   out,
		mu:    &sync.Mutex{},
		buf:   buf,
	}
}

func (h *consoleHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.inner.Enabled(ctx, level)
}

func (h *consoleHandler) Handle(ctx context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.buf.Reset()
	if err := h.inner.Handle(ctx, r); err != nil {
		return err //nolint:wrapcheck // handler chain passes errors through unchanged
	}
	attrs := bytes.TrimRight(h.buf.Bytes(), "\n")

	line := make([]byte, 0, 64+len(r.Message)+len(attrs))
	if !r.Time.IsZero() {
		line = h.paint(line, ansiDim, r.Time.Format("15:04:05.000"))
		line = append(line, ' ')
	}
	level := r.Level.String()
	for len(level) < 5 {
		level += " "
	}
	line = h.paint(line, levelColor(r.Level), level)
	line = append(line, ' ')
	line = append(line, r.Message...)
	if len(attrs) > 0 {
		line = append(line, ' ')
		line = append(line, attrs...)
	}
	line = append(line, '\n')

	_, err := h.out.Write(line)
	return err //nolint:wrapcheck // write errors are reported as-is, like slog's handlers
}

func (h *consoleHandler) paint(dst []byte, color, s string) []byte {
	if !h.color {
		return append(dst, s...)
	}
	dst = append(dst, color...)
	dst = append(dst, s...)
	return append(dst, ansiReset...)
}

func levelColor(l slog.Level) string {
	switch {
	case l >= slog.LevelError:
		return ansiRed
	case l >= slog.LevelWarn:
		return ansiYellow
	case l >= slog.LevelInfo:
		return ansiBlue
	default:
		return ansiGray
	}
}

func (h *consoleHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	c := *h
	c.inner = h.inner.WithAttrs(attrs)
	return &c
}

func (h *consoleHandler) WithGroup(name string) slog.Handler {
	c := *h
	c.inner = h.inner.WithGroup(name)
	return &c
}

// isTerminal reports whether w is a character device such as a terminal, and
// colors are not disabled with the NO_COLOR environment variable.
func isTerminal(w io.Writer) bool {
	if _, ok := os.LookupEnv("NO_COLOR"); ok {
		return false
	}
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}
