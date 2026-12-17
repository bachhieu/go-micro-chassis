# Testing

- Test names: `TestXDoesY` (`TestRollbackErrorsAreKept`), no underscores.
- Table-driven tests: `name` field first, `t.Run(tt.name, ...)`;
  `t.Parallel()` where safe.
- Assertions use the standard library (`t.Fatalf` / `t.Errorf`); no testify.
- `t.Helper()` is the first line of every helper that can fail the test.
- `t.Cleanup` over `defer` for teardown.
- Test failure paths: rollback, timeout, panic, cancellation, concurrent
  shutdown.
- No goroutine leaks: packages with goroutines call
  `chassistest.VerifyTestMain(m)` from `TestMain` (`goleak.VerifyTestMain`
  where importing `chassistest` would make a cycle: `app`, `app/health`).
- No `time.Sleep` as synchronization. Time-dependent code takes a clock;
  tests use a fake clock, channels, or `testing/synctest`.
- Network, files outside `t.TempDir()`, and wall-clock time in unit tests are
  bugs. Integration tests needing containers use `//go:build integration`,
  read their server address from a `CHASSIS_TEST_*` variable (defaults in
  the Makefile) and skip when it is empty. Run them with `make dev-up` (the
  servers of `compose.yaml`) and `make test-integration`.
- Golden files live under `testdata/` and are regenerated with an `-update`
  flag, never edited by hand.
- Benchmarks for hot paths use `b.ReportAllocs()`; `make bench` runs them and
  `docs/benchmarks/` holds the baseline.
- Every module type has a `TestModuleContract` that calls
  `chassistest.RunModuleContract`.
- Complete Go programs in `README.md` and `docs/guide/` are compiled by
  `go test ./docs`, which also checks the links.
- After a change to a config struct, run `make docs`; CI runs `make docs-diff`.
- Focused run: `go test ./app -run TestX -count=1`. Adapters with their own
  `go.mod` (`transport/grpc`, `transport/fiber`, `database/sqldb`,
  `database/redb`, `resilience`, `messaging`, `messaging/redisstream`,
  `messaging/mqtt`, ...) are tested from their folder
  or with `make test`, which runs every module in `go.work`.
