// Package chassiserr holds the lifecycle error model: Error (module, phase,
// code, cause, rollback errors, panic stack), AggregateError, error codes and
// sentinels, plus Recover and Safe to turn panics in module goroutines into
// errors.
//
// Match a kind of failure with a pattern:
//
//	errors.Is(err, &chassiserr.Error{Code: chassiserr.CodePanic})
package chassiserr
