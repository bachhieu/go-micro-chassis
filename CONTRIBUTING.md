# Contributing

## Before you start

- Read [AGENTS.md](AGENTS.md) for repository rules and
  [.agents/context/](.agents/context/) for architecture rules, Go style and
  testing conventions.
- For changes to the `Module` contract, lifecycle semantics, error model or
  security behavior, write or update an ADR in [docs/adr/](docs/adr/) first.

## Workflow

1. Create a branch from `main`.
2. Make one logical change. Add tests, including failure paths.
3. Run `make check` (and `make test-race` if you have CGO available).
4. Commit using [Conventional Commits](https://www.conventionalcommits.org/).
5. Open a pull request and fill in the template.

## Adding a dependency

The core module keeps fewer than 5 direct dependency families. A new direct
dependency in the root `go.mod` must be justified in the pull request.
Adapters that need a driver live in their own Go module.

## Changelog

Add a line under `## [Unreleased]` in [CHANGELOG.md](CHANGELOG.md) for any
user-visible change.
