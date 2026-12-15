// Package singleflight coalesces concurrent calls with the same key into
// one call to the dependency, whose result every caller shares, so that a
// burst of identical requests, e.g. on a cache miss, costs one query.
//
//	var users singleflight.Group[*User]
//	u, _, err := users.Do(ctx, id, func(ctx context.Context) (*User, error) {
//		return db.LoadUser(ctx, id)
//	})
//
// It fits only results that can be shared: the same value and error go to
// every caller of the key, so callers must not mutate them, and the call
// must not depend on who asked, such as the caller's permissions, unless
// that is part of the key. It wraps golang.org/x/sync/singleflight.
package singleflight

import (
	"context"
	"fmt"
	"runtime/debug"

	"golang.org/x/sync/singleflight"

	"github.com/bachhieu/go-micro-chassis/app/apperr"
)

// Group coalesces calls by key. The zero value is ready to use; a Group
// must not be copied after first use. It is safe for concurrent use.
type Group[T any] struct {
	g singleflight.Group
}

// Do runs fn for key unless a call for key is already in flight, in which
// case it waits for that call instead, and returns its value and error.
// shared reports whether the result went to more than one caller.
//
// The shared call is not tied to one caller: fn receives the context of
// the caller that started it, without its cancellation but with its values
// (trace, request ID) and deadline. A caller whose ctx ends stops waiting
// and gets an error wrapping the cause of ctx, while the call goes on for
// the others; the deadline still bounds it, so it cannot outlive the first
// caller's budget. A later caller with a longer deadline can thus get that
// call's deadline error. When the first caller has no deadline, nothing
// stops the call once every caller gave up: bound fn itself, e.g. with
// timeout.Do.
//
// A panic in fn is recovered and returned to every caller as an
// *apperr.Error with apperr.CodePanic wrapping apperr.ErrPanic, with the
// stack in Error.Stack, instead of crashing the process. fn must not call
// runtime.Goexit: the callers would then wait until their ctx ends.
func (g *Group[T]) Do(ctx context.Context, key string, fn func(ctx context.Context) (T, error)) (v T, shared bool, err error) {
	if err := context.Cause(ctx); err != nil {
		return v, false, fmt.Errorf("singleflight: %w", err)
	}
	ch := g.g.DoChan(key, func() (any, error) {
		dctx, cancel := detach(ctx)
		defer cancel()
		return call(dctx, fn)
	})
	select {
	case r := <-ch:
		// Only call stores a value, always of type T.
		v, _ = r.Val.(T)
		return v, r.Shared, r.Err
	case <-ctx.Done():
		return v, false, fmt.Errorf("singleflight: %w", context.Cause(ctx))
	}
}

// Forget makes the next Do for key start a new call instead of joining the
// one in flight, e.g. after the data behind key changed. Callers already
// waiting still get the result of the earlier call.
func (g *Group[T]) Forget(key string) {
	g.g.Forget(key)
}

// detach keeps the values and the deadline of ctx but not its
// cancellation, so that one caller giving up does not fail the call for
// the others.
func detach(ctx context.Context) (context.Context, context.CancelFunc) {
	d := context.WithoutCancel(ctx)
	if deadline, ok := ctx.Deadline(); ok {
		return context.WithDeadline(d, deadline)
	}
	return d, func() {}
}

// call runs fn and turns a panic into an error: x/sync/singleflight would
// otherwise re-panic in a new goroutine, which cannot be recovered.
func call[T any](ctx context.Context, fn func(ctx context.Context) (T, error)) (v any, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = apperr.NewPanicError("", "", r, debug.Stack())
		}
	}()
	return fn(ctx)
}
