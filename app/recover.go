package app

import (
	"runtime/debug"

	"github.com/bachhieu/go-micro-chassis/app/apperr"
)

// Recover turns a panic in the current goroutine into an error. Defer it at
// the top of every goroutine a module starts, with a named error result:
//
//	go func() (err error) {
//		defer Recover(&err)
//		return w.consume(ctx)
//	}()
//
// A panic becomes an *Error with CodePanic wrapping ErrPanic; the stack is
// kept in Error.Stack (never in Error()) and logged by App when the error
// reaches it, e.g. returned from Start. Without a panic, err is unchanged.
//
// App already recovers panics in Validate, Init, Start and Stop; a panic in
// another goroutine cannot be recovered by App and kills the process, so
// such goroutines must use Recover (or Safe).
func Recover(err *error) {
	if r := recover(); r != nil && err != nil {
		*err = apperr.NewPanicError("", "", r, debug.Stack())
	}
}

// Safe wraps fn so that a panic in it is returned as an error (see Recover).
// It fits errgroup and similar APIs:
//
//	g, ctx := errgroup.WithContext(ctx)
//	g.Go(Safe(func() error { return w.consume(ctx) }))
//	ready()
//	return g.Wait()
func Safe(fn func() error) func() error {
	return func() (err error) {
		defer Recover(&err)
		return fn()
	}
}
