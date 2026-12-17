package sink

import (
	"context"
	"errors"
	"log/slog"
	"time"
)

// ErrRejected marks a Send error that trying again cannot fix, such as a
// malformed request: the batch is dropped at once.
var ErrRejected = errors.New("rejected")

// Entry is one log record.
type Entry struct {
	Time  time.Time
	Level slog.Level
	// Line is the record as one line of JSON, as the json format prints it,
	// without the newline.
	Line []byte
}

// Sender writes records to one log server. Its methods are never called at
// the same time.
type Sender interface {
	// Init reads the config section and returns the shared part of it. It
	// does not connect: a log server that is down must not stop the service.
	Init(ctx context.Context) (Config, error)
	// Send writes the entries in order and returns how many were written. The
	// rest is sent again, unless the error wraps ErrRejected.
	Send(ctx context.Context, entries []Entry) (int, error)
	// Close releases the connection.
	Close() error
}
