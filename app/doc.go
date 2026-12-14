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
//   - Error, AggregateError, codes and sentinels: lifecycle failures. Match a
//     kind of failure with errors.Is(err, &app.Error{Code: app.CodePanic});
//   - Recover and Safe: turn panics in module goroutines into errors.
//
// The project is in Phase 0 (foundation). The public API is a draft and will
// change before v1.0. See docs/architecture-plan.html for the full design.
package app
