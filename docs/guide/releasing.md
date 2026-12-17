# Releasing

## Versions

Every module has its own [semantic version](https://semver.org) and tag:

| Module | Tag |
| --- | --- |
| core (repository root) | `v0.2.0` |
| adapter, such as `database/sqldb` | `database/sqldb/v0.2.0` |

The examples are not released.

- Before v1, a minor version may break the API. The changelog says what to
  change.
- From v1, only a major version breaks it. A new method in the `app.Module`
  interface is such a break, since every module implements it.
- Deprecate first: mark the symbol `// Deprecated:` with its replacement, and
  keep it for at least one minor version.

The metric names and the config keys belong to the API too.

## Compatibility

An adapter needs the core version in its `go.mod`, or a newer one with the
same major version. Before v1, use the versions released together.

| Core | Adapters | Go |
| --- | --- | --- |
| not released | not released | 1.26 |

Add a row per core release. The modules support the two latest Go releases.

## Before the first release

`make release-check` fails today, for these reasons:

1. There is no `LICENSE`. The owner of the project must choose one.
2. The adapters need each other and the core through `replace` and `v0.0.0`.
   Users of a module do not get its `replace` directives. After the core has a
   tag, require that tag in each adapter and delete the `replace` lines;
   `go.work` still joins the modules for development.
3. The changelog has no section for a version.

## Steps

Release the core first, then the adapters that need the new version. Modules
that others need go first: `messaging` before `messaging/mqtt`.

1. See what changed: `make api-diff BASE=v0.1.0`.
2. In `CHANGELOG.md`, move the entries to `## [0.2.0] - YYYY-MM-DD`, or
   `## [database/sqldb/v0.2.0] - YYYY-MM-DD` without the `v` of a core tag.
   Include what users must change and the known limitations.
3. Run `make check test-race`, then `make dev-up test-integration`.
4. Run `make release-check TAG=v0.2.0`.
5. Merge to `main`, then push the tag.
6. The [release workflow](../../.github/workflows/release.yml) checks the tag
   again and drafts a GitHub release with the SBOM. Read it and publish it.

A published version cannot be changed: the Go module proxy keeps it. For a
bad release, publish a fixed version and add a `retract` line to `go.mod`.

## Release gate

| Condition | Checked by |
| --- | --- |
| CI passes on the supported Go versions | `ci.yml` |
| Race and integration tests pass | `release.yml` |
| No goroutine leak | `chassistest.VerifyTestMain` in the tests |
| Benchmarks compared with the [baseline](../benchmarks/README.md) | you |
| API changes reviewed | `api` job of each pull request, then you |
| [Security audit](security.md#audit) has no gap you do not accept | you |
| A sample runs on Docker and Kubernetes | you, with `examples/chassis-demo` |
