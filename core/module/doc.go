// Package module defines the contract of a lifecycle module (Module,
// Validator, HealthChecker) and the ordered registry the app keeps them in.
//
// Order of registration is the lifecycle order: modules are initialized and
// started in the order they were added and stopped in reverse (ADR 0003).
// The registry rejects duplicate names and any registration after it has been
// sealed, which the app does when it starts running.
package module
