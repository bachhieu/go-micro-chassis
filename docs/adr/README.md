# Architecture decision records

Each significant architecture decision is recorded as a numbered Markdown file
in this directory, using [0000-template.md](0000-template.md).

## When to write an ADR

ADRs are written **just in time, per piece of work** — not all up front, and
not necessarily before coding starts.

For each piece of work (e.g. "module registry", "error model"):

1. If it needs a decision that is not settled yet, ask the maintainer, then
   write the ADR as `Proposed`.
2. Implement code and tests. If the code shows the decision is wrong, edit the
   ADR freely while it is `Proposed`.
3. Mark the ADR `Accepted` and **commit it together with the code**. Code that
   depends on a decision is never committed while its ADR is still `Proposed`.

Exceptions and notes:

- ADRs that can change the `Module` interface (currently 0002, which settles
  B3) are `Accepted` **before** writing the code that depends on that
  interface, so the contract does not change under finished code.
- A decision already written in `AGENTS.md` or the architecture plan may wait
  for its ADR; it is still binding in the meantime.
- The "Needed before" column below is the latest phase by which each ADR must
  be `Accepted`.

## Process

1. Copy the template to `NNNN-short-title.md` using the number from the index.
2. Status starts as `Proposed`. Change it to `Accepted` in the same commit as
   the code it governs (or on its own if no code depends on it yet).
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
| [0003](0003-client-managers-and-module-ordering.md) | Client managers per package and registration-order lifecycle | Phase 1 | B4 | Accepted |
| 0002 | Lifecycle contract and startup rollback semantics | Phase 1 | B3, B2 | Planned |
| 0007 | Error model: ChassisError, sentinels, AggregateError | Phase 1 | B6 | Planned |
| 0011 | Context model | Phase 1 | — | Planned |
| [0006](0006-config-loading.md) | Global config: koanf, YAML/JSON, env `__`, UnmarshalKey per section, Viper-style Get | Phase 2 | — | Accepted |
| 0004 | Expose `*slog.Logger` directly | Phase 2 | — | Planned |
| 0008 | Optional modules and degraded mode | Phase 2 | — | Planned |
| 0009 | Security baseline: secrets and redaction (TLS part in Phase 3) | Phase 2 | — | Planned |
| 0005 | Transport abstraction and adapter boundaries | Phase 3 | — | Planned |
| [0012](0012-drain-delay.md) | Drain delay: keep serving for a while after the stop signal | Phase 3 | B5 | Accepted |
| 0001 | Multi-module repository | Phase 4 (first adapter) | — | Planned (already decided in AGENTS.md) |
| [0013](0013-authentication.md) | Authentication: checking tokens and logging in are separate | Phase 5 | — | Accepted |
| [0014](0014-outbox.md) | Outbox: store data and publish a message, or neither | Phase 5 | — | Accepted |
| [0015](0015-inbox.md) | Inbox: handle each message once | Phase 5 | — | Accepted |
| 0010 | Adapter versioning and compatibility | Phase 4 | — | Planned |
