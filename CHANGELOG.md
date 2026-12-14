# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- Repository skeleton: Go module, draft `Module` contract, CI, lint and
  vulnerability scanning.
- Architecture and roadmap document (`docs/architecture-plan.html`).
- `config` package: global config initialized once (`Init`/`MustInit`) from
  YAML/JSON files, `PREFIX_A__B` environment variables, defaults and
  overrides with fixed precedence; modules read typed sections with
  `UnmarshalKey` (validated, strict on unknown keys); Viper-style `Get*`
  accessors; `New`/`ReplaceCfg` for tests (ADR 0006).
- `logger` package: configures the standard `slog` default logger from the
  `log` config section (level, json/text/console with colored levels, source);
  logs to stdout with an
  optional rotating file (lumberjack) with its own level and format
  (default info, json; never colored); redacts values of sensitive keys;
  `WithAttrs` adds context attributes to every record logged with that ctx.
- Internal module registry: registration order, required/optional
  criticality, duplicate-name detection, atomic batch add, seal after run.

### Removed

- `DependencyProvider` from the draft `Module` contract: modules run in
  registration order (ADR 0003).
