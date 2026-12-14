# Architecture decision records

Each significant architecture decision is recorded as a numbered Markdown file
in this directory, using [0000-template.md](0000-template.md).

## When to write an ADR

ADRs are written **just in time, per phase** — not all up front.

- Before starting a phase, write the ADRs listed for that phase in the index
  below. Code that depends on a decision must not be written before its ADR
  is `Accepted`.
- ADRs that can change the `Module` interface (currently 0003 and 0002) are
  written first, before any code of the phase that needs them.
- A decision already written in `AGENTS.md` or the architecture plan may wait
  until the phase that needs it; it is still binding in the meantime.

## Process

1. Copy the template to `NNNN-short-title.md` using the number from the index.
2. Status starts as `Proposed`. Once agreed, change it to `Accepted`.
3. A decision is never edited away: to change it, write a new ADR and mark the
   old one `Superseded by NNNN`.
4. When an ADR settles an item from section 1.2 ("Quyết định còn mở") of
   [architecture-plan.html](../architecture-plan.html), move it to the quick
   decisions table (1.1) in the same change.
5. Update the status column of the index below.

## Index

Ordered by the phase that needs them. Within a phase, write in the listed
order.

| ADR | Title | Needed before | Settles | Status |
|-----|-------|---------------|---------|--------|
| 0003 | Dependency graph and constructor injection | Phase 1 | B4 | Planned |
| 0002 | Lifecycle contract and startup rollback semantics | Phase 1 | B3, B2 | Planned |
| 0007 | Error model: ChassisError, sentinels, AggregateError | Phase 1 | B6 | Planned |
| 0011 | Context model | Phase 1 | — | Planned |
| 0006 | Config library (koanf) and precedence | Phase 2 | — | Planned |
| 0004 | Expose `*slog.Logger` directly | Phase 2 | — | Planned |
| 0008 | Optional modules and degraded mode | Phase 2 | — | Planned |
| 0009 | Security baseline: secrets and redaction (TLS part in Phase 3) | Phase 2 | — | Planned |
| 0005 | Transport abstraction and adapter boundaries | Phase 3 | B5 | Planned |
| 0001 | Multi-module repository | Phase 4 (first adapter) | — | Planned (already decided in AGENTS.md) |
| 0010 | Adapter versioning and compatibility | Phase 4 | — | Planned |
