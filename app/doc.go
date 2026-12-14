// Package app is the application runtime of go-micro-chassis: it registers
// modules and drives them through a deterministic lifecycle:
//
//	Register → Validate → Init → Start → (running) → Stop
//
// Business logic stays in the service; app only orchestrates modules. The
// module contract lives in core/module and lifecycle errors in
// core/chassiserr.
//
// The project is in Phase 0 (foundation). The public API is a draft and will
// change before v1.0. See docs/architecture-plan.html for the full design.
package app
