// Package chassis is a modular application runtime for Go microservices.
//
// It standardizes how a service is configured, initialized, run, observed and
// stopped. Business logic stays in the service; chassis only orchestrates
// modules through a deterministic lifecycle:
//
//	Register → Validate → Init → Start → (running) → Stop
//
// The project is in Phase 0 (foundation). The public API is a draft and will
// change before v1.0. See docs/architecture-plan.html for the full design.
package chassis
