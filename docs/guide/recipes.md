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
`TrySubmit` fails at once. The queue is in memory: a crash loses it. For work
that must not be lost, publish a message.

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

Every replica runs the job. To run it in one replica at a time, let them share a
lock in Redis, with a client of `redb`:

```yaml
schedulers:
  reports:
    single_replica: true
    redis_client: cache
    lock_key: orders:scheduler:reports
```

The replica with the lock runs all jobs of the scheduler. When it stops, another one
takes over within 5s; when it dies, within 15s. While Redis is down no replica runs
them, and a run that was due meanwhile is not made up for: let a job look for all the
work that is left, not for the work of its hour. In rare cases, such as a Redis
failover, two replicas run the same job: make it safe to run twice.

## Consume messages

```go
package orders

import (
	"context"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/brokers"
	"github.com/bachhieu/go-micro-chassis/brokers/redisstream"
	"github.com/bachhieu/go-micro-chassis/database/redb"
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

## Store data and publish a message, or neither

A process can die between the commit of an order and its message. With
`brokers/outbox` the message is written in the same transaction, and sent afterwards.

```go
package orders

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/brokers"
	"github.com/bachhieu/go-micro-chassis/brokers/kafka"
	"github.com/bachhieu/go-micro-chassis/brokers/outbox"
)

// register adds the outbox after the database and the broker it uses. Its section
// is outbox.orders.
func register(a *app.App, database app.Module) (*outbox.Outbox, error) {
	events := kafka.New("orders")
	box := outbox.New("orders", events)
	return box, a.Register(database, events, box)
}

func create(ctx context.Context, db *sql.DB, box *outbox.Outbox, id string, body []byte) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("create order: %w", err)
	}
	defer func() { _ = tx.Rollback() }() // does nothing after Commit
	if _, err := tx.ExecContext(ctx, "INSERT INTO orders (id) VALUES ($1)", id); err != nil {
		return fmt.Errorf("create order: %w", err)
	}
	msg := &brokers.Message{Topic: "orders.created", Key: id, Payload: body}
	if err := box.Add(ctx, tx, msg); err != nil {
		return fmt.Errorf("create order: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("create order: %w", err)
	}
	return nil
}
```

Copy the table from `brokers/outbox/schema/postgres.sql` or `mysql.sql` into a
migration. A message may be sent twice, with the same `Message.ID`: its handler must
accept that, with `brokers/inbox` below. Messages with the same topic and `Key` keep
their order. Watch `chassis_outbox_oldest_age_seconds` and `chassis_outbox_failed`.
Set `outbox.<name>.keep` to keep sent messages for a while, to look into a problem.

## Handle a message once

Brokers, and the outbox, deliver a message at least once. With `brokers/inbox` the
handler records the `Message.ID` in the transaction of its change, and a copy that
arrives later is skipped.

```go
package stock

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/brokers"
	"github.com/bachhieu/go-micro-chassis/brokers/inbox"
	"github.com/bachhieu/go-micro-chassis/brokers/nats"
)

// register adds the inbox before the consumer that uses it. Its section is
// inbox.stock.
func register(a *app.App, database app.Module) error {
	box := inbox.New("stock")
	events := nats.New("events", nats.WithSubscription("orders.created", box.Handler(reserve)))
	return a.Register(database, box, events)
}

// reserve runs once per order, in the transaction of the inbox.
func reserve(ctx context.Context, tx *sql.Tx, msg *brokers.Message) error {
	if _, err := tx.ExecContext(ctx, "UPDATE stock SET reserved = reserved + 1 WHERE order_id = $1", msg.Key); err != nil {
		return fmt.Errorf("reserve: %w", err)
	}
	return nil
}
```

A handler that opens its own transaction calls `box.Claim(ctx, tx, msg)` in it, and
skips the message when it returns false. Copy the table from
`brokers/inbox/schema/postgres.sql` or `mysql.sql` into a migration. Set
`inbox.<name>.keep` longer than the broker may deliver a message again.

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

Register `httpclient.Module()`, and name the service in the section `clients.http`:

```yaml
clients:
  http:
    payment:
      base_url: http://payment:8080
      timeout: 5s
      retry: { max_attempts: 3 }
      breaker: { failure_threshold: 5 }
```

```go
package orders

import (
	"context"
	"net/http"
	"net/url"

	httpclient "github.com/bachhieu/go-micro-chassis/client/http"
	"github.com/bachhieu/go-micro-chassis/contract"
)

// ErrNotPaid is what the caller of this service hears.
var ErrNotPaid = contract.NotFound(404001, "the order is not paid")

type payment struct {
	Amount int `json:"amount"`
}

func paymentOf(ctx context.Context, orderID string) (payment, error) {
	var p payment
	client, err := httpclient.GetClient("payment")
	if err != nil {
		return p, err
	}
	err = client.Get(ctx, "/payments/"+url.PathEscape(orderID), &p)
	if httpclient.StatusOf(err) == http.StatusNotFound {
		return p, ErrNotPaid.Wrap(err)
	}
	return p, err
}
```

The client reads the response of `contract`; set `format: json` for a service without
it. Retries and the breaker are off by default. Only GET, PUT, DELETE and requests with
an `Idempotency-Key` are sent again, and only without an answer or after a 502, 503 or
504. A service that is down does not change `/readyz`.

For gRPC, register `grpcclient.Module()` from `client/grpc`:

```yaml
clients:
  grpc:
    stock:
      target: dns:///stock-headless:50051 # a headless Service: calls go to every pod
      insecure: true # no TLS, inside a network that is trusted
      retry: { methods: ["/shop.Stock/Get"] }
```

```go
conn, err := grpcclient.GetClient("stock")
if err != nil {
	return err
}
item, err := pb.NewStockClient(conn).Get(ctx, &pb.GetRequest{Id: id})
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

With gRPC every method needs a token, except those named as public:

```go
srv := grpcserver.New(register,
	grpcserver.WithAuth(verifier),
	grpcserver.WithPublic("/shop.Orders/List"),
	grpcserver.WithRole("/shop.Orders/Delete", "order-admin"))
```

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

## Answer a retry without running it twice

Nothing to write in the handler: list the routes in the config. It works for
`transport/http` and `transport/fiber`.

```yaml
idempotency:
  enabled: true
  redis_client: cache # a client of section redis; empty: in memory, for one replica
  routes:
    required: # no key: 400; Redis down: 503
      - "POST /orders 72h" # keeps the response for 72h; without a time, for ttl
      - "POST /orders/{id}/pay"
    optional: # no key or Redis down: the handler runs unchecked
      - "POST /notes"
```

The client sends a new `Idempotency-Key`, such as a UUID, for each operation and
the same one for its retries. A retry gets the stored response with
`Idempotency-Replayed: true`, or a 409 while the first request still runs.

- Set `lock_ttl` longer than the slowest handler.
- The stored response is sent before the service checks who calls. A retry must
  therefore send the same `caller_headers`, `Authorization` and `Cookie` by
  default: add the header of your API keys.
- The log record `idempotency enabled` lists the routes. Check it: a misspelled
  route protects nothing.
- It is not exactly-once. Package
  [`idempotency`](../../idempotency/idempotency.go) tells when a handler can run
  again.

## Send a notification

```go
package orders

import (
	"context"
	"errors"
	"fmt"

	"github.com/bachhieu/go-micro-chassis/noti"
	"github.com/bachhieu/go-micro-chassis/noti/mail"
	"github.com/bachhieu/go-micro-chassis/resilience/retry"
)

// confirm emails a customer. main registers the channel:
//
//	_ = a.RegisterOptional(mail.Module()) // section noti.mail
func confirm(ctx context.Context, to string) error {
	mailer, err := mail.GetClient("default") // section noti.mail.default
	if err != nil {
		return fmt.Errorf("get mail client: %w", err)
	}
	return retry.Do(ctx, retry.DefaultPolicy(), func(ctx context.Context) error {
		return mailer.Send(ctx, mail.Message{To: []string{to}, Subject: "Your order", Text: "Thank you."})
	}, retry.WithRetryIf(func(err error) bool { return !errors.Is(err, noti.ErrRejected) }))
}
```

`Send` waits for the provider and does not retry. In a request, hand it to a
worker, as in [Run work after the response](#run-work-after-the-response). A
retry can send twice when the answer of the provider is lost.

| Channel | Package | Section | Sends |
| --- | --- | --- | --- |
| Email over SMTP | `noti/mail` | `noti.mail.<name>` | text, HTML, attachments |
| Telegram bot | `noti/telegram` | `noti.telegram.<name>` | a message to a chat |
| Discord bot | `noti/discord` | `noti.discord.<name>` | a message to a channel |
| Firebase push | `noti/firebase` | `noti.firebase.<name>` | a push to devices or a topic |

`firebase.ErrUnregistered` means that the device is gone: delete it.

## Store files

```go
package orders

import (
	"context"
	"fmt"
	"io"

	"github.com/bachhieu/go-micro-chassis/storage/s3"
)

// saveInvoice stores a file and returns a link to it. main registers the module:
//
//	_ = a.Register(s3.Module()) // section storage.s3
func saveInvoice(ctx context.Context, id string, pdf io.Reader) (string, error) {
	files, err := s3.GetClient("invoices") // section storage.s3.invoices
	if err != nil {
		return "", fmt.Errorf("get s3 client: %w", err)
	}
	key := "invoices/" + id + ".pdf"
	if err := files.Upload(ctx, key, pdf, s3.UploadOptions{ContentType: "application/pdf"}); err != nil {
		return "", fmt.Errorf("upload invoice: %w", err)
	}
	return files.PresignGet(ctx, key) // works for presign_expiry, 15m
}
```

Anyone who has the link can open the file. With `PresignPut` a browser uploads
without passing through the service: the size is not limited, so check it with
`Info` afterwards. For MinIO, set `endpoint` and `path_style: true`.

## Encrypt stored data

```go
package orders

import (
	"fmt"

	"github.com/bachhieu/go-micro-chassis/crypto"
)

// sealPhone returns text to store. keys comes from crypto.Load in main, which
// reads section crypto and fails without a key.
func sealPhone(keys *crypto.Keys, phone string) string {
	return keys.Encrypt([]byte(phone))
}

func openPhone(keys *crypto.Keys, stored string) (string, error) {
	phone, err := keys.Decrypt(stored)
	if err != nil {
		return "", fmt.Errorf("decrypt phone: %w", err)
	}
	return string(phone), nil
}
```

Encrypted text cannot be searched for. To replace a key, add the new one, make it
`active_key`, encrypt again what `NeedsRotation` reports, then remove the old one.
For passwords use `crypto.HashPassword`, for webhooks `crypto.Sign` and
`crypto.VerifySignature`.

## Run something in one replica only

```go
lock, err := redb.Obtain(ctx, redis, "orders:close-day", time.Minute)
if errors.Is(err, redb.ErrLockHeld) {
	return nil // another replica does it
}
if err != nil {
	return err
}
ctx, release := lock.Hold(ctx)
defer release()
return closeDay(ctx)
```

`Hold` keeps the lock until `release`, however long the work takes. If the lock is
lost, `ctx` ends, with `redb.ErrLockLost` as its cause: pass it to the work. Two
processes can still hold the lock in rare cases, such as a Redis failover: make the
work safe to run twice.

For cron jobs, see `single_replica` in [Run a job on a schedule](#run-a-job-on-a-schedule).

## Migrate the database

Migrations run as their own step, never in `Init`: several replicas start at
once. Give the binary a `migrate` subcommand as
[`examples/chassis-demo`](../../examples/chassis-demo/main.go) does, and use
`sqldb.WithMinSchemaVersion` so that a service deployed before its migration
stops at startup. `chassis generate migration NAME` writes the next file.
