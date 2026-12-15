// Package apperr holds the lifecycle errors of an app: Error (module,
// phase, code, cause), AggregateError, the phases, the codes and the
// sentinel errors. Match a kind of failure with
// errors.Is(err, &apperr.Error{Code: apperr.CodePanic}).
package apperr

import (
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
)

// Phase is the lifecycle step in which an error happened.
type Phase string

// Lifecycle phases, in execution order.
const (
	PhaseRegister Phase = "register"
	PhaseValidate Phase = "validate"
	PhaseInit     Phase = "init"
	PhaseStart    Phase = "start"
	PhaseStop     Phase = "stop"
	PhaseShutdown Phase = "shutdown"
)

// Code is a machine-readable error code, stable across releases, for logs,
// metrics and alerts.
type Code string

// Error codes.
const (
	CodeRegisterFailed Code = "REGISTER_FAILED"
	CodeValidateFailed Code = "VALIDATE_FAILED"
	CodeInitFailed     Code = "INIT_FAILED"
	CodeStartFailed    Code = "START_FAILED"
	CodeStopFailed     Code = "STOP_FAILED"
	// CodeRuntimeFailed means a module's Start returned, with an error or
	// unexpectedly, after the module was ready and before shutdown.
	CodeRuntimeFailed Code = "RUNTIME_FAILED"
	CodePanic         Code = "PANIC"
	CodeTimeout       Code = "TIMEOUT"
	// CodeAddrConflict means two modules are configured to listen on the
	// same port.
	CodeAddrConflict Code = "ADDR_CONFLICT"
)

// Sentinel errors. Check them with errors.Is.
var (
	// ErrDuplicateModule means two modules were registered with the same name.
	ErrDuplicateModule = errors.New("duplicate module")
	// ErrRegistrationClosed means a module was registered after Run.
	ErrRegistrationClosed = errors.New("registration closed")
	// ErrInvalidModule means a nil module or a module with an invalid name.
	ErrInvalidModule = errors.New("invalid module")
	// ErrAlreadyRunning means Run was called more than once.
	ErrAlreadyRunning = errors.New("chassis: already running")
	// ErrNotRunning means Shutdown was called before Run.
	ErrNotRunning = errors.New("chassis: not running")
	// ErrStartupTimeout means modules did not become ready before the
	// startup deadline.
	ErrStartupTimeout = errors.New("chassis: startup timeout")
	// ErrShutdownTimeout means modules did not stop before the shutdown
	// deadline.
	ErrShutdownTimeout = errors.New("chassis: shutdown timeout")
	// ErrPanic is the cause of every Error with CodePanic.
	ErrPanic = errors.New("panic")
	// ErrAddrConflict is the cause of every Error with CodeAddrConflict.
	ErrAddrConflict = errors.New("address conflict")
)

// Error is a lifecycle failure with the module and phase it happened in.
//
// Error() never contains the panic stack trace: it is kept in Stack, for
// server logs only.
type Error struct {
	// Module is the module name, empty for app-level errors.
	Module string
	// Phase is the lifecycle phase.
	Phase Phase
	// Code is the machine-readable code.
	Code Code
	// Cause is the underlying error; errors.Is and errors.As look through it.
	Cause error
	// Rollback holds errors from stopping already started modules after
	// this failure, if any.
	Rollback []error
	// Stack is the goroutine stack of a recovered panic. Log it on the
	// server; never return it to clients.
	Stack []byte
}

// Error formats the error as
//
//	module "postgres": init: INIT_FAILED: dial tcp: connection refused
func (e *Error) Error() string {
	var b strings.Builder
	if e.Module != "" {
		b.WriteString("module ")
		b.WriteString(strconv.Quote(e.Module))
	} else {
		b.WriteString("chassis")
	}
	if e.Phase != "" {
		b.WriteString(": ")
		b.WriteString(string(e.Phase))
	}
	if e.Code != "" {
		b.WriteString(": ")
		b.WriteString(string(e.Code))
	}
	if e.Cause != nil {
		b.WriteString(": ")
		b.WriteString(e.Cause.Error())
	}
	if len(e.Rollback) > 0 {
		fmt.Fprintf(&b, " (rollback: %d error(s): %v)", len(e.Rollback), errors.Join(e.Rollback...))
	}
	return b.String()
}

// Unwrap returns the cause and the rollback errors, so errors.Is and
// errors.As see all of them.
func (e *Error) Unwrap() []error {
	errs := make([]error, 0, 1+len(e.Rollback))
	if e.Cause != nil {
		errs = append(errs, e.Cause)
	}
	return append(errs, e.Rollback...)
}

// Is reports whether target is an *Error whose non-empty Module, Phase and
// Code all match e. It lets callers test for a kind of failure:
//
//	errors.Is(err, &Error{Code: CodePanic})
//	errors.Is(err, &Error{Module: "postgres", Phase: PhaseInit})
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	if !ok {
		return false
	}
	return (t.Module == "" || t.Module == e.Module) &&
		(t.Phase == "" || t.Phase == e.Phase) &&
		(t.Code == "" || t.Code == e.Code)
}

// LogValue logs the error as a group of module, phase, code and cause, so
// log.Error(ctx, "startup failed", "err", err) keeps the fields queryable. The
// stack is not included; log it explicitly where needed.
func (e *Error) LogValue() slog.Value {
	attrs := make([]slog.Attr, 0, 5)
	if e.Module != "" {
		attrs = append(attrs, slog.String("module", e.Module))
	}
	attrs = append(attrs,
		slog.String("phase", string(e.Phase)),
		slog.String("code", string(e.Code)),
	)
	if e.Cause != nil {
		attrs = append(attrs, slog.String("cause", e.Cause.Error()))
	}
	if len(e.Rollback) > 0 {
		attrs = append(attrs, slog.String("rollback", errors.Join(e.Rollback...).Error()))
	}
	return slog.GroupValue(attrs...)
}

// NewPanicError converts a recovered panic value into an *Error with
// CodePanic. The cause wraps ErrPanic, and the recovered value if it is an
// error; the stack goes to Stack only.
func NewPanicError(module string, phase Phase, recovered any, stack []byte) *Error {
	var cause error
	if err, ok := recovered.(error); ok {
		cause = fmt.Errorf("%w: %w", ErrPanic, err)
	} else {
		cause = fmt.Errorf("%w: %v", ErrPanic, recovered)
	}
	return &Error{Module: module, Phase: phase, Code: CodePanic, Cause: cause, Stack: stack}
}

// AggregateError holds several lifecycle failures, e.g. every module that
// failed to stop during shutdown, in the order they happened.
type AggregateError struct {
	Errors []*Error
}

// Error lists one failure per line; a single failure is printed as is.
func (a *AggregateError) Error() string {
	switch len(a.Errors) {
	case 0:
		return "chassis: no errors"
	case 1:
		return a.Errors[0].Error()
	}
	var b strings.Builder
	fmt.Fprintf(&b, "chassis: %d errors:", len(a.Errors))
	for _, e := range a.Errors {
		b.WriteString("\n  - ")
		b.WriteString(e.Error())
	}
	return b.String()
}

// Unwrap returns every failure, so errors.Is and errors.As look into each.
func (a *AggregateError) Unwrap() []error {
	errs := make([]error, len(a.Errors))
	for i, e := range a.Errors {
		errs[i] = e
	}
	return errs
}

// HasModule reports whether any failure belongs to the named module.
func (a *AggregateError) HasModule(name string) bool {
	for _, e := range a.Errors {
		if e.Module == name {
			return true
		}
	}
	return false
}

// ByPhase returns the failures that happened in phase p.
func (a *AggregateError) ByPhase(p Phase) []*Error {
	var out []*Error
	for _, e := range a.Errors {
		if e.Phase == p {
			out = append(out, e)
		}
	}
	return out
}
