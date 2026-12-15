// Package app is the application runtime of go-micro-chassis: it registers
// modules and drives them through a deterministic lifecycle:
//
//	Register → Validate → Init → Start → (running) → Stop
//
// Business logic stays in the service; app only orchestrates modules. The
// package holds everything a service needs to run:
//
//   - App: New, Register / RegisterOptional, Run, Shutdown, start-up banner;
//   - Module, Validator, HealthChecker: the contract of a lifecycle module.
//     Modules are initialized and started in registration order and stopped
//     in reverse (ADR 0003);
//   - Config: the "app" config section (name, version, environment, where
//     the instance runs), passed to modules with ConfigFromContext;
//   - Health, Ready, Started, Live: the probes, from the HealthChecker
//     modules (see package app/health);
//   - Recover and Safe: turn panics in module goroutines into errors.
//
// Sub-packages:
//
//   - app/apperr: Error, AggregateError, phases, codes and sentinels. Match a
//     kind of failure with errors.Is(err, &apperr.Error{Code: apperr.CodePanic});
//   - app/health: health Status, Result, Report, Prober and the Checker;
//   - app/buildinfo: commit, build time and Go version of the binary;
//   - app/internal: banner and module registry.
//
// The project is in Phase 0 (foundation). The public API is a draft and will
// change before v1.0. See docs/architecture-plan.html for the full design.
package app
