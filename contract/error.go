package contract

import (
	"context"
	"errors"
	"fmt"
	"sync"
)

// Kind tells what went wrong, whatever the service. Its value is the HTTP
// status, and the first three digits of every code of that kind.
type Kind int

// The kinds of errors.
const (
	KindInvalidArgument Kind = 400
	KindUnauthorized    Kind = 401
	KindForbidden       Kind = 403
	KindNotFound        Kind = 404
	KindConflict        Kind = 409
	KindTooManyRequests Kind = 429
	KindInternal        Kind = 500
	KindUnavailable     Kind = 503
	KindTimeout         Kind = 504
)

// codesPerKind is how many codes a kind has: 404000 to 404999 for 404.
const codesPerKind = 1000

// Errors for when the caller needs no code of its own. Their codes end in 000.
var (
	ErrInvalidArgument = InvalidArgument(400000, "invalid request")
	ErrUnauthorized    = Unauthorized(401000, "unauthorized")
	ErrForbidden       = Forbidden(403000, "forbidden")
	ErrNotFound        = NotFound(404000, "not found")
	ErrConflict        = Conflict(409000, "conflict")
	ErrTooManyRequests = TooManyRequests(429000, "too many requests")
	ErrInternal        = Internal(500000, "internal server error")
	ErrUnavailable     = Unavailable(503000, "service unavailable")
	ErrTimeout         = Timeout(504000, "timeout")
)

// Error is an error the caller is told about: it receives Code and Message,
// never the cause.
//
// Declare errors once, as package variables, with NotFound, Conflict, ...:
// these panic when the code does not belong to the kind or is already used.
// For one request, derive an error from the variable with Wrap or WithMessage.
type Error struct {
	Code    int
	Message string
	cause   error
}

// InvalidArgument declares an error of KindInvalidArgument (400xxx).
func InvalidArgument(code int, message string) *Error {
	return declare(KindInvalidArgument, code, message)
}

// Unauthorized declares an error of KindUnauthorized (401xxx): the caller is
// not known.
func Unauthorized(code int, message string) *Error {
	return declare(KindUnauthorized, code, message)
}

// Forbidden declares an error of KindForbidden (403xxx): the caller is known
// and has no right to do this.
func Forbidden(code int, message string) *Error { return declare(KindForbidden, code, message) }

// NotFound declares an error of KindNotFound (404xxx).
func NotFound(code int, message string) *Error { return declare(KindNotFound, code, message) }

// Conflict declares an error of KindConflict (409xxx).
func Conflict(code int, message string) *Error { return declare(KindConflict, code, message) }

// TooManyRequests declares an error of KindTooManyRequests (429xxx).
func TooManyRequests(code int, message string) *Error {
	return declare(KindTooManyRequests, code, message)
}

// Internal declares an error of KindInternal (500xxx).
func Internal(code int, message string) *Error { return declare(KindInternal, code, message) }

// Unavailable declares an error of KindUnavailable (503xxx).
func Unavailable(code int, message string) *Error { return declare(KindUnavailable, code, message) }

// Timeout declares an error of KindTimeout (504xxx).
func Timeout(code int, message string) *Error { return declare(KindTimeout, code, message) }

// declared holds the codes in use, to refuse one that is declared twice.
var declared struct {
	mu    sync.Mutex
	codes map[int]string // code to message
}

func declare(kind Kind, code int, message string) *Error {
	if Kind(code/codesPerKind) != kind {
		panic(fmt.Sprintf("contract: code %d (%s) must be between %d000 and %d999", code, message, kind, kind))
	}
	declared.mu.Lock()
	defer declared.mu.Unlock()
	if other, ok := declared.codes[code]; ok {
		panic(fmt.Sprintf("contract: code %d is declared twice (%q, %q): declare errors as package variables", code, other, message))
	}
	if declared.codes == nil {
		declared.codes = make(map[int]string)
	}
	declared.codes[code] = message
	return &Error{Code: code, Message: message}
}

// From returns the Error in the chain of err. Any other error is ErrTimeout
// when a deadline has passed and else ErrInternal, with err as the cause.
func From(err error) *Error {
	var e *Error
	switch {
	case errors.As(err, &e):
		return e
	case errors.Is(err, context.DeadlineExceeded):
		return ErrTimeout.Wrap(err)
	default:
		return ErrInternal.Wrap(err)
	}
}

// Kind returns the kind of e.
func (e *Error) Kind() Kind { return Kind(e.Code / codesPerKind) }

// Wrap returns a copy of e caused by err. The caller does not see err.
func (e *Error) Wrap(err error) *Error {
	c := *e
	c.cause = err
	return &c
}

// WithMessage returns a copy of e with another message for the caller.
func (e *Error) WithMessage(message string) *Error {
	c := *e
	c.Message = message
	return &c
}

// Error returns the code, the message and the cause: it is for logs.
func (e *Error) Error() string {
	if e.cause != nil {
		return fmt.Sprintf("%d %s: %v", e.Code, e.Message, e.cause)
	}
	return fmt.Sprintf("%d %s", e.Code, e.Message)
}

// Unwrap returns the cause.
func (e *Error) Unwrap() error { return e.cause }

// Is reports whether target is an Error with the same code, so that
// errors.Is finds the declared variable behind Wrap and WithMessage.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error) //nolint:errorlint // errors.Is walks the chain
	return ok && t.Code == e.Code
}
