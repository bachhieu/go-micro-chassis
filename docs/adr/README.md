# Architecture decision records

Each significant architecture decision is recorded as a numbered Markdown file
in this directory, using [0000-template.md](0000-template.md).

## Process

1. Copy the template to `NNNN-short-title.md` with the next free number.
2. Status starts as `Proposed`. Once agreed, change it to `Accepted`.
3. A decision is never edited away: to change it, write a new ADR and mark the
   old one `Superseded by NNNN`.
4. When an ADR settles an item from section 1.2 ("Quyết định còn mở") of
   [architecture-plan.html](../architecture-plan.html), move it to the quick
   decisions table (1.1) in the same change.

## Index

| ADR | Title | Status |
|-----|-------|--------|
| 0001 | Multi-module repository | Planned |
| 0002 | Lifecycle contract and startup rollback semantics | Planned (open: B3) |
| 0003 | Dependency graph and constructor injection | Planned (open: B4) |
| 0004 | Expose `*slog.Logger` directly | Planned |
| 0005 | Transport abstraction and adapter boundaries | Planned |
| 0006 | Config library (koanf) and precedence | Planned |
| 0007 | Error model: ChassisError, sentinels, AggregateError | Planned |
| 0008 | Optional modules and degraded mode | Planned |
| 0009 | Security baseline: TLS, secrets, redaction | Planned |
| 0010 | Adapter versioning and compatibility | Planned |
| 0011 | Context model | Planned |
