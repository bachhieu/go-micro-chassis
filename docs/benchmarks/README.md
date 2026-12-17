# Benchmarks

[`baseline.txt`](baseline.txt) is the output of `make bench BENCH_COUNT=10` on
2026-12-17 (Windows, i5-13600K, Go 1.26.12). The budgets come from section 10
of the [architecture plan](../architecture-plan.html).

| What | Benchmark | Baseline | Budget |
| --- | --- | --- | --- |
| Startup, 5 modules | `Startup5Modules` | 52 µs | 100 ms |
| Shutdown, 5 modules | `Shutdown5Modules` | 20 µs | 50 ms |
| State change of a module | `Transition` (two changes) | 62 ns | 10 µs |
| Health check, no dependency, no cache | `Health5Modules` | 13 µs | 5 ms |
| HTTP middleware | `Middleware` minus `Handler` | 5 µs | 50 µs |

The modules of these benchmarks do nothing, so the numbers are the cost of
the chassis alone. Its memory overhead (budget: 5 MB) is not measured yet.

Record a new baseline when a change is meant to alter the numbers, and say so
in the commit. CI only checks that the benchmarks run: shared runners are too
noisy to compare times.
