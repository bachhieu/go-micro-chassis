package logger

import (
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
