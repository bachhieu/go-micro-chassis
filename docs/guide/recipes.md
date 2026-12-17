# Recipes

## Stop without losing work

Nothing to write: `Serve` turns SIGTERM into a graceful stop. The service
still answers for `app.lifecycle.drain_delay`. Then the public API stops first
and answers the requests in flight, then the worker pools run
their queue (`drain: true`), then the databases close. Everything shares
`app.lifecycle.shutdown_timeout`.

Long work must watch its context: it is cancelled when the deadline passes.
On Kubernetes, see [operations](operations.md#shutdown).

## Run work after the response

```go
package orders

import (
	"context"
	"net/http"

	"github.com/bachhieu/go-micro-chassis/contract"
	httpserver "github.com/bachhieu/go-micro-chassis/transport/http"
	"github.com/bachhieu/go-micro-chassis/worker"
)

var errBusy = contract.Unavailable(503001, "try again later")

// create answers once the email is queued. emails is registered in main:
//
//	emails := worker.New("emails") // section workers.emails
func create(emails *worker.Pool, send func(context.Context) error) http.Handler {
	return httpserver.HandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
		// The task keeps the trace and the request ID, not the cancellation.
		if err := emails.Submit(r.Context(), send); err != nil {
			return errBusy.Wrap(err)
		}
		return httpserver.Created(w, nil)
	})
}
```

`Submit` waits while the queue is full, as long as the request does;
`TrySubmit` fails at once. The queue is in memory: a crash loses it. For work that must not be lost,
publish a message.

## Run a job on a schedule

```go
package orders

import (
	"context"
	"fmt"
	"time"

	"github.com/bachhieu/go-micro-chassis/scheduler"
)

// reports returns a module; its section schedulers.reports can change the
// schedule or turn the job off.
func reports(count func(context.Context) error) (*scheduler.Scheduler, error) {
	s := scheduler.New("reports")
	if err := s.Add("count-orders", "@hourly", count, scheduler.WithTimeout(time.Minute)); err != nil {
		return nil, fmt.Errorf("add job: %w", err)
	}
	return s, nil
}
```

Every replica runs the job. If it must run once, take a lock in the database.

## Consume messages

```go
package orders

import (
	"context"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/database/redb"
	"github.com/bachhieu/go-micro-chassis/brokers"
	"github.com/bachhieu/go-micro-chassis/brokers/redisstream"
)

// register adds Redis, then the consumer that uses it.
func register(a *app.App, handle func(context.Context, *brokers.Message) error) error {
	redis, err := redb.InstallClientManager()
	if err != nil {
		return err
	}
	return a.Register(redis, redisstream.NewConsumer("order-events", handle))
}
```

Section `consumers.order-events` names the Redis client, the stream and the
group. Delivery is at least once, so the handler must be idempotent. Set
`dead_letter`, or a message that keeps failing is dropped with an error log.

The other brokers have one client to publish and to consume, which opens its
own connection:

```go
package orders

import (
	"context"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/brokers"
	"github.com/bachhieu/go-micro-chassis/brokers/kafka"
)

// register adds a client that consumes "orders.created" and returns it, to
// publish with.
func register(a *app.App, handle brokers.Handler) (brokers.Publisher, error) {
	client := kafka.New("orders", kafka.WithSubscription("orders.created", handle))
	return client, a.Register(client)
}
```

| Broker | Package | Section | `Message.Topic` | Name that replicas share |
|---|---|---|---|---|
| Kafka | `brokers/kafka` | `kafka.<name>` | topic | `group` |
| NATS | `brokers/nats` | `nats.<name>` | subject | `group` |
| RabbitMQ | `brokers/rabbitmq` | `rabbitmq.<name>` | routing key, or queue without an exchange | the queue |
| MQTT | `brokers/mqtt` | `mqtt.<name>` | topic | `shared_group` |

A missing topic, stream or queue of the first three fails `Init`. Set
`declare: true` to create it instead, in development for example.
`chassis generate consumer NAME` writes a handler with its test.

## Trace a request

Register `observability.New()` first and set `observability.tracing.enabled`.
Servers, `sqldb`, `redb` and the broker adapters then make spans. Pass the
context of the request everywhere: logs made with it carry `trace_id` and
`request_id`. For a span of your own:

```go
package orders

import (
	"context"

	"go.opentelemetry.io/otel"
)

var tracer = otel.Tracer("orders")

func price(ctx context.Context) {
	_, span := tracer.Start(ctx, "orders.price")
	defer span.End()
}
```

## Call another service safely

```go
package orders

import (
	"context"

	"github.com/bachhieu/go-micro-chassis/resilience/retry"
)

// charge retries with a growing wait, until ctx is done. Retry only calls
// that are safe to repeat.
func charge(ctx context.Context, call func(context.Context) error) error {
	return retry.Do(ctx, retry.DefaultPolicy(), call)
}
```

`resilience` also has a circuit breaker, a rate limiter, a bulkhead, a
timeout and a singleflight.

## Let only logged-in users in

```go
verifier := oidc.New() // auth/oidc, reads section auth.oidc
_ = a.Register(verifier)

orders := httpserver.HandlerFunc(listOrders)
mux.Handle("GET /orders", httpserver.Authenticate(orders, verifier))
mux.Handle("GET /admin/orders", httpserver.Authenticate(httpserver.RequireRole(orders, "order-admin"), verifier))
```

The handler gets the caller with `auth.UserFrom(r.Context())`. With Fiber:
`r.Group("/orders", fiberserver.Authenticate(verifier))` and
`auth.UserFrom(c.Context())`.

A 401 for a good token is most often its audience: run with `log.level: debug`,
and the record `request not authenticated` tells why. In Keycloak, add an
audience mapper to the client that asks for the token, or give the user a role of
this service.

## Log people in

```go
_ = a.Register(login.Module()) // auth/login, reads auth.login.<name>

mux.Handle("GET /login/google", httpserver.HandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
	google, err := login.GetClient("google")
	if err != nil {
		return err
	}
	return google.Redirect(w, r)
}))
mux.Handle("GET /login/google/callback", httpserver.HandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
	google, err := login.GetClient("google")
	if err != nil {
		return err
	}
	user, err := google.Callback(w, r)
	if err != nil {
		return err
	}
	return startSession(w, r, user) // yours
}))
```

Find the account by `user.Issuer` and `user.ID`. Use `user.Email` for that only
when `user.EmailVerified` is true.

With Fiber, set the cookies yourself:

```go
location, cookie := google.Start()
c.Append("Set-Cookie", cookie.String())
return c.Redirect().To(location)

// in the callback
c.Append("Set-Cookie", google.ClearedCookie().String())
query, err := url.ParseQuery(string(c.Request().URI().QueryString()))
if err != nil {
	return contract.ErrInvalidArgument.Wrap(err)
}
user, err := google.Finish(c.Context(), c.Cookies(google.CookieName()), query)
```

## Run something in one replica only

```go
lock, err := redb.Obtain(ctx, redis, "orders:close-day", time.Minute)
if errors.Is(err, redb.ErrLockHeld) {
	return nil // another replica does it
}
if err != nil {
	return err
}
defer func() { _ = lock.Release(context.WithoutCancel(ctx)) }()
```

Longer work calls `lock.Refresh` before the time is over. Two processes can still
hold it in rare cases, such as a Redis failover: make the work safe to run twice.

## Migrate the database

Migrations run as their own step, never in `Init`: several replicas start at
once. Give the binary a `migrate` subcommand as
[`examples/chassis-demo`](../../examples/chassis-demo/main.go) does, and use
`sqldb.WithMinSchemaVersion` so that a service deployed before its migration
stops at startup. `chassis generate migration NAME` writes the next file.
