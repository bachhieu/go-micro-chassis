# Testing

Package [`chassistest`](../../chassistest/doc.go) is for the tests of services
and adapters.

## A service

```go
package orders

import (
	"errors"
	"testing"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/chassistest"
)

// VerifyTestMain fails the package if a goroutine is left behind.
func TestMain(m *testing.M) { chassistest.VerifyTestMain(m) }

func TestServiceRunsWithoutCache(t *testing.T) {
	rec := chassistest.NewRecorder()
	db := chassistest.NewFakeModule("db", chassistest.WithRecorder(rec))
	cache := chassistest.NewFakeModule("cache", chassistest.WithInitError(errors.New("down")))

	a := app.Instance()
	if err := errors.Join(a.Register(db), a.RegisterOptional(cache)); err != nil {
		t.Fatal(err)
	}
	stop := chassistest.Start(t, a) // waits until every module is ready
	chassistest.AssertDegraded(t, a, "cache")

	if err := stop(); err != nil { // as SIGTERM does
		t.Fatal(err)
	}
	chassistest.AssertStopOrder(t, rec, "db")
}
```

A process has one app, so one test per package can run `app.Instance()`. Test
handlers and modules directly, without an app.

## A module

`RunModuleContract` checks what the app relies on: `Stop` without `Start`,
`Stop` called again, `Start` that returns when cancelled, and so on. Every
module of the chassis runs it.

```go
package orders

import (
	"testing"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/worker"
)

func TestModuleContract(t *testing.T) {
	chassistest.RunModuleContract(t, func(testing.TB) app.Module {
		return worker.New("emails", worker.WithConfig(worker.DefaultConfig()))
	})
}
```

Metrics: `chassistest` reads what a module reports, see
[`metrics.go`](../../chassistest/metrics.go). Time: use `testing/synctest`.

## Failure scenarios

The scenarios the architecture plan requires, and the test of each.

| Scenario | Test |
| --- | --- |
| `Init` or `Start` fails after others succeeded | `app/test` `TestRequiredStartupFailures` |
| Rollback itself fails | `app/test` `TestRollbackErrorsAreKept` |
| `Init` or `Start` hangs | `app/test` `TestRequiredStartupFailures`, `TestTotalStartupTimeout` |
| Panic in `Init`, `Start`, `Stop` | `app/test` `TestRequiredStartupFailures`, `TestStopFailures` |
| Panic in a goroutine of a module | `app/test` `TestGoroutinePanicStopsAppWithStack` |
| `Stop` fails or passes the deadline; the others still stop | `app/test` `TestStopFailures` |
| `Run` and `Shutdown` at the same time | `app/test` `TestRunAndShutdownMisuse` |
| Duplicate name, registration after `Run` | `app/test` `TestRegisterErrors` |
| Optional module fails: degraded, still ready | `app/test` `TestOptionalModuleFailuresDegrade` |
| Live during shutdown, not ready | `app/test` `TestReadyLive` |
| Requests in flight at shutdown | `transport/http` `TestShutdownDrainsInFlight`, `transport/http/test` `TestShutdownUnderLoad` |
| Message being handled at shutdown | `brokers` `TestDispatcherProcessesConcurrentlyAndDrainsOnStop`, `TestDispatcherStopDeadlineAbandons` |
| Task panics or hangs | `worker` `TestFailuresAndPanicsAreReported`, `TestStopDeadlineCancelsTasks` |
| Client used before `Init` | `database/sqldb`, `database/redb` `TestClientLifecycleErrors` |
| Database connections cut while running | `database/sqldb`, `database/redb` `TestIntegrationReconnectsAfterConnectionsAreKilled` |
| Broker unavailable | `brokers/mqtt`, `brokers/kafka` `TestIntegrationWrongBrokerFailsInit`, `brokers/nats` `TestIntegrationWrongURLFailsInit` |
| Consumer dies with a message | `brokers/redisstream` `TestIntegrationClaimsEntryOfDeadConsumer` |
| Message that keeps crashing its consumer | `brokers/nats`, `brokers/rabbitmq` `TestIntegrationPoisonMessageIsNotHandled` |
| Replicas join and leave while messages flow | `brokers/kafka` `TestIntegrationGroupLosesNothingInRebalance` |
| Replica that runs the cron jobs goes away | `database/redb` `TestIntegrationSchedulerRunsInOneReplica` |
| Crash between sending a message and deleting it | `brokers/outbox` `TestIntegrationSlowBrokerAndCrash` |
| Message that the broker refuses | `brokers/outbox` `TestIntegrationBadMessageDoesNotBlockOthers` |
| Message delivered again, or to two replicas at once | `brokers/inbox` `TestIntegrationHandlerCallsOnce`, `TestIntegrationReplicasHandleOnce` |
| Broker restarted while running | `brokers/kafka`, `brokers/mqtt`, `brokers/rabbitmq` `TestIntegrationReconnectsAfterBrokerRestart`, `brokers/nats` `TestIntegrationReconnectsAfterServerRestart`, `brokers/redisstream` `TestIntegrationRecoversAfterRedisRestart` |

## Load and benchmarks

```sh
make soak SOAK=10m                  # load, then a shutdown: no request may be lost
make bench BENCH_COUNT=10 > new.txt
make bench-compare OLD=docs/benchmarks/baseline.txt NEW=new.txt
```

Compare only runs of the same machine. The numbers and their budgets are in
[benchmarks](../benchmarks/README.md).
