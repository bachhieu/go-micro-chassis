// Package resilience groups the building blocks that protect a service
// from slow or failing dependencies and from overload. Each one is its own
// package and wraps a well-known library with a config struct, validation
// and the error conventions of the chassis:
//
//   - retry: bounded retries with exponential backoff and jitter, error
//     classification and a time budget (cenkalti/backoff).
//   - circuitbreaker: stop calling a dependency that keeps failing
//     (sony/gobreaker).
//   - ratelimit: token-bucket limits, global or per key such as a client IP
//     (golang.org/x/time/rate).
//   - bulkhead: cap the concurrent calls to a dependency and fail fast when
//     it is saturated (golang.org/x/sync/semaphore).
//
// None of them is applied by default: retrying an operation with side
// effects, such as a payment or a publish, can duplicate it unless it has an
// idempotency key or is deduplicated downstream.
//
// The usual order around one call, from the outside in, is
// ratelimit -> bulkhead -> retry -> circuitbreaker -> timeout -> call: the
// breaker sees every attempt and the retry stops as soon as it opens.
package resilience
