//go:build integration

package rabbitmq_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"go.opentelemetry.io/otel/attribute"

	"github.com/bachhieu/go-micro-chassis/brokers"
	"github.com/bachhieu/go-micro-chassis/brokers/rabbitmq"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/resilience/retry"
)

// Integration tests run against a real broker: make dev-up, then
// make test-integration. They are skipped when CHASSIS_TEST_RABBITMQ_URL is
// empty.

const testUser = "chassis"

func baseConfig(t *testing.T) rabbitmq.Config {
	t.Helper()
	url := os.Getenv("CHASSIS_TEST_RABBITMQ_URL")
	if url == "" {
		t.Skip("CHASSIS_TEST_RABBITMQ_URL not set; run make dev-up and make test-integration")
	}
	cfg := rabbitmq.DefaultConfig()
	cfg.URLs = []string{url}
	cfg.Username = testUser
	cfg.Password = config.Secret(os.Getenv("CHASSIS_TEST_RABBITMQ_PASSWORD"))
	cfg.Declare = true
	cfg.HandlerTimeout = 10 * time.Second
	cfg.Retry = retry.Policy{MaxAttempts: 2, InitialInterval: time.Millisecond, MaxInterval: time.Millisecond, Multiplier: 1}
	return cfg
}

func newName() string { return "chassis-it-" + brokers.NewID()[:8] }

// channel returns a channel of the test itself.
func channel(t *testing.T) *amqp.Channel {
	t.Helper()
	conn, err := amqp.DialConfig(os.Getenv("CHASSIS_TEST_RABBITMQ_URL"), amqp.Config{
		Vhost: "/",
		SASL:  []amqp.Authentication{&amqp.PlainAuth{Username: testUser, Password: os.Getenv("CHASSIS_TEST_RABBITMQ_PASSWORD")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	ch, err := conn.Channel()
	if err != nil {
		t.Fatal(err)
	}
	return ch
}

// newQueue returns the name of a queue, deleted when the test ends.
func newQueue(t *testing.T) string {
	t.Helper()
	name := newName()
	t.Cleanup(func() { _, _ = channel(t).QueueDelete(name, false, false, false) })
	return name
}

// newExchange returns the name of an exchange, deleted when the test ends.
func newExchange(t *testing.T) string {
	t.Helper()
	name := newName()
	t.Cleanup(func() { _ = channel(t).ExchangeDelete(name, false, false) })
	return name
}

func newClient(cfg rabbitmq.Config, opts ...rabbitmq.Option) *rabbitmq.Client {
	return rabbitmq.New("it", append([]rabbitmq.Option{rabbitmq.WithConfig(cfg)}, opts...)...)
}

// start runs client and returns its stop function.
func start(t *testing.T, c *rabbitmq.Client) func(timeout time.Duration) error {
	t.Helper()
	ctx := context.Background()
	if err := c.Init(ctx); err != nil {
		t.Fatal(err)
	}
	ready, result := make(chan struct{}), make(chan error, 1)
	go func() { result <- c.Start(ctx, sync.OnceFunc(func() { close(ready) })) }()
	select {
	case <-ready:
	case err := <-result:
		_ = c.Stop(ctx)
		t.Fatalf("Start = %v before ready", err)
	}
	var once sync.Once
	var err error
	stop := func(timeout time.Duration) error {
		once.Do(func() {
			ctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			err = errors.Join(c.Stop(ctx), <-result)
		})
		return err
	}
	t.Cleanup(func() { _ = stop(15 * time.Second) })
	return stop
}

type inbox struct {
	mu   sync.Mutex
	msgs []*brokers.Message
}

func (in *inbox) handle(_ context.Context, m *brokers.Message) error {
	in.mu.Lock()
	defer in.mu.Unlock()
	in.msgs = append(in.msgs, m)
	return nil
}

func (in *inbox) payloads() map[string]int {
	in.mu.Lock()
	defer in.mu.Unlock()
	got := map[string]int{}
	for _, m := range in.msgs {
		got[string(m.Payload)]++
	}
	return got
}

func (in *inbox) first() *brokers.Message {
	in.mu.Lock()
	defer in.mu.Unlock()
	return in.msgs[0]
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func publish(t *testing.T, c *rabbitmq.Client, topic, payload string) *brokers.Message {
	t.Helper()
	msg := &brokers.Message{Topic: topic, Payload: []byte(payload)}
	msg.SetHeader("tenant", "a")
	if err := c.Publish(t.Context(), msg); err != nil {
		t.Fatal(err)
	}
	return msg
}

func TestIntegrationConsumeAndAck(t *testing.T) {
	for _, queueType := range []string{rabbitmq.QueueQuorum, rabbitmq.QueueClassic} {
		t.Run(queueType, func(t *testing.T) {
			cfg, queue := baseConfig(t), newQueue(t)
			cfg.QueueType = queueType
			var first, second inbox
			c := newClient(cfg, rabbitmq.WithSubscription(queue, first.handle))
			stop := start(t, c)
			if err := c.Check(t.Context()); err != nil {
				t.Fatalf("Check = %v", err)
			}
			sent := publish(t, c, queue, "one")
			eventually(t, "the message", func() bool { return first.payloads()["one"] == 1 })
			if err := stop(15 * time.Second); err != nil {
				t.Fatal(err)
			}
			got := first.first()
			if got.ID == "" || got.ID != sent.ID || got.Header("tenant") != "a" || got.Topic != queue || got.Delivery != 1 {
				t.Fatalf("received %+v, sent %+v", got, sent)
			}

			c = newClient(cfg, rabbitmq.WithSubscription(queue, second.handle))
			start(t, c)
			publish(t, c, queue, "two")
			eventually(t, "the second message", func() bool { return second.payloads()["two"] == 1 })
			if len(second.payloads()) != 1 {
				t.Fatalf("an acknowledged message was delivered again: %v", second.payloads())
			}
		})
	}
}

// Every queue bound to the exchange gets the messages that match its keys.
func TestIntegrationExchangeRoutesByKey(t *testing.T) {
	cfg := baseConfig(t)
	cfg.Exchange = newExchange(t)
	var orders, all inbox
	c := newClient(cfg,
		rabbitmq.WithSubscription(newQueue(t), orders.handle, "orders.*.created", "orders.*.paid"),
		rabbitmq.WithSubscription(newQueue(t), all.handle, "#"))
	start(t, c)
	publish(t, c, "orders.1.created", "created")
	publish(t, c, "orders.1.paid", "paid")
	publish(t, c, "users.1.created", "user")
	eventually(t, "every message", func() bool { return len(all.payloads()) == 3 && len(orders.payloads()) == 2 })
	if orders.payloads()["user"] != 0 {
		t.Fatal("a message that matches no key was delivered")
	}
	if got := orders.first().Topic; got != "orders.1.created" {
		t.Errorf("Topic = %q, want the routing key", got)
	}
}

func TestIntegrationUnroutableMessageFails(t *testing.T) {
	cfg := baseConfig(t)
	cfg.Exchange = newExchange(t)
	queue := newQueue(t)
	var in inbox
	c := newClient(cfg, rabbitmq.WithSubscription(queue, in.handle, "known"))
	start(t, c)
	var wg sync.WaitGroup
	for i := range 100 { // the returns must go to the right calls
		wg.Go(func() {
			topic, want := "known", error(nil)
			if i%2 == 0 {
				topic, want = "unknown", rabbitmq.ErrUnroutable
			}
			if err := c.Publish(t.Context(), &brokers.Message{Topic: topic, Payload: []byte(fmt.Sprint(i))}); !errors.Is(err, want) {
				t.Errorf("Publish to %s = %v, want %v", topic, err, want)
			}
		})
	}
	wg.Wait()
	eventually(t, "the routed messages", func() bool { return len(in.payloads()) == 50 })

	cfg.Mandatory = false
	optional := newClient(cfg)
	start(t, optional)
	publish(t, optional, "unknown", "nobody listens")
}

func TestIntegrationFailedMessageGoesToDeadLetter(t *testing.T) {
	cfg, queue := baseConfig(t), newQueue(t)
	cfg.DeadLetter = newQueue(t)
	c := newClient(cfg, rabbitmq.WithSubscription(queue, func(context.Context, *brokers.Message) error {
		return errors.New("cannot handle")
	}))
	start(t, c)
	sent := publish(t, c, queue, "bad")

	var dead inbox
	start(t, newClient(baseConfig(t), rabbitmq.WithSubscription(cfg.DeadLetter, dead.handle)))
	eventually(t, "the dead letter", func() bool { return dead.payloads()["bad"] == 1 })
	d := dead.first()
	if d.ID != sent.ID || d.Header(brokers.HeaderDeadLetterTopic) != queue ||
		d.Header(brokers.HeaderDeadLetterReason) != "cannot handle" || d.Header("tenant") != "a" {
		t.Fatalf("dead letter = %+v", d)
	}
}

func TestIntegrationReplicasSplitMessages(t *testing.T) {
	cfg, queue := baseConfig(t), newQueue(t)
	var a, b inbox
	ca := newClient(cfg, rabbitmq.WithSubscription(queue, a.handle))
	start(t, ca)
	start(t, newClient(cfg, rabbitmq.WithSubscription(queue, b.handle)))
	const n = 200
	for i := range n {
		publish(t, ca, queue, fmt.Sprint(i))
	}
	eventually(t, "every message", func() bool { return len(a.payloads())+len(b.payloads()) >= n })
	gotA, gotB := a.payloads(), b.payloads()
	if len(gotA) == 0 || len(gotB) == 0 {
		t.Fatalf("one replica got everything: %d and %d", len(gotA), len(gotB))
	}
	for i := range n {
		if p := fmt.Sprint(i); gotA[p]+gotB[p] != 1 {
			t.Errorf("message %s handled %d times", p, gotA[p]+gotB[p])
		}
	}
}

// Messages still running, or waiting, at the shutdown deadline are delivered
// again.
func TestIntegrationAbandonedMessagesAreRedelivered(t *testing.T) {
	cfg, queue := baseConfig(t), newQueue(t)
	cfg.Concurrency = 1
	blocked := make(chan struct{})
	c := newClient(cfg, rabbitmq.WithSubscription(queue, func(ctx context.Context, _ *brokers.Message) error {
		close(blocked)
		<-ctx.Done()
		return ctx.Err()
	}))
	stop := start(t, c)
	publish(t, c, queue, "slow")
	<-blocked
	publish(t, c, queue, "waiting")
	if err := stop(200 * time.Millisecond); err == nil {
		t.Fatal("Stop = nil, want the deadline error of the abandoned handler")
	}

	var second inbox
	start(t, newClient(cfg, rabbitmq.WithSubscription(queue, second.handle)))
	eventually(t, "both messages", func() bool {
		return second.payloads()["slow"] == 1 && second.payloads()["waiting"] == 1
	})
}

// A message that was delivered too often, as after crashes, goes to the dead
// letter queue without the handler.
func TestIntegrationPoisonMessageIsNotHandled(t *testing.T) {
	cfg, queue := baseConfig(t), newQueue(t)
	cfg.MaxDeliveries = 1
	cfg.DeadLetter = newQueue(t)
	var in inbox
	c := newClient(cfg, rabbitmq.WithSubscription(queue, in.handle))
	if err := c.Init(t.Context()); err != nil { // creates the queues
		t.Fatal(err)
	}
	publish(t, c, queue, "poison")
	if err := c.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	crashed := channel(t)
	eventually(t, "the first delivery", func() bool {
		_, ok, err := crashed.Get(queue, false)
		return err == nil && ok
	})
	if err := crashed.Close(); err != nil { // without an ack, as in a crash
		t.Fatal(err)
	}

	start(t, newClient(cfg, rabbitmq.WithSubscription(queue, in.handle)))
	dead := channel(t)
	eventually(t, "the dead letter", func() bool {
		d, ok, err := dead.Get(cfg.DeadLetter, true)
		return err == nil && ok && string(d.Body) == "poison"
	})
	if len(in.payloads()) != 0 {
		t.Fatal("the handler ran")
	}
}

// The client reads a queue again once somebody who deleted it created it
// again.
func TestIntegrationDeletedQueueIsReadAgain(t *testing.T) {
	cfg, queue := baseConfig(t), newQueue(t)
	var in inbox
	c := newClient(cfg, rabbitmq.WithSubscription(queue, in.handle))
	start(t, c)
	ch := channel(t)
	if _, err := ch.QueueDelete(queue, false, false, false); err != nil {
		t.Fatal(err)
	}
	eventually(t, "a failing check", func() bool { return c.Check(t.Context()) != nil })
	if _, err := ch.QueueDeclare(queue, true, false, false, false, amqp.Table{amqp.QueueTypeArg: "quorum"}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "a healthy check", func() bool { return c.Check(t.Context()) == nil })
	publish(t, c, queue, "again")
	eventually(t, "the message", func() bool { return in.payloads()["again"] == 1 })
}

func TestIntegrationReportsLag(t *testing.T) {
	cfg, queue := baseConfig(t), newQueue(t)
	cfg.Concurrency = 1
	metrics := chassistest.NewMetrics(t)
	release, entered := make(chan struct{}), make(chan struct{}, 10)
	c := newClient(cfg,
		rabbitmq.WithSubscription(queue, func(context.Context, *brokers.Message) error {
			entered <- struct{}{}
			<-release
			return nil
		}),
		rabbitmq.WithProcessorOptions(brokers.WithMeterProvider(metrics.Provider)))
	stop := start(t, c)
	for i := range 4 {
		publish(t, c, queue, fmt.Sprint(i))
	}
	<-entered
	lag := func() float64 {
		v, ok := metrics.Value(t, "chassis.brokers.consumer.lag",
			attribute.String("consumer", "it"),
			attribute.String("messaging.system.name", "rabbitmq"),
			attribute.String("messaging.destination.name", queue))
		if !ok {
			t.Fatal("no lag reported")
		}
		return v
	}
	eventually(t, "a lag of 3", func() bool { return lag() == 3 })
	close(release)
	eventually(t, "no lag", func() bool { return lag() == 0 })
	if err := stop(15 * time.Second); err != nil {
		t.Fatal(err)
	}
}

func TestIntegrationMissingTopologyFails(t *testing.T) {
	cfg, queue := baseConfig(t), newName()
	cfg.Declare = false
	var in inbox
	err := newClient(cfg, rabbitmq.WithSubscription(queue, in.handle)).Init(t.Context())
	if err == nil || !strings.Contains(err.Error(), "queue "+queue+" does not exist") {
		t.Fatalf("Init = %v, want the missing queue", err)
	}
	withExchange := cfg
	withExchange.Exchange = newName()
	err = newClient(withExchange).Init(t.Context())
	if err == nil || !strings.Contains(err.Error(), "exchange "+withExchange.Exchange+" does not exist") {
		t.Fatalf("Init = %v, want the missing exchange", err)
	}
}

func TestIntegrationWrongAddressOrPasswordFailsInit(t *testing.T) {
	closedPort, password := baseConfig(t), baseConfig(t)
	closedPort.URLs = []string{"amqp://127.0.0.1:1"}
	closedPort.ConnectTimeout = 500 * time.Millisecond
	password.Password = "wrong"
	for name, cfg := range map[string]rabbitmq.Config{"closed port": closedPort, "password": password} {
		t.Run(name, func(t *testing.T) {
			c := newClient(cfg)
			if err := c.Init(t.Context()); err == nil {
				t.Fatal("Init = nil")
			}
			if err := c.Stop(t.Context()); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// The broker is stopped and started again while the client runs: the client
// reports it unhealthy and refuses to publish, then reconnects by itself and
// goes on consuming. It needs the name of the broker's container in
// CHASSIS_TEST_RABBITMQ_CONTAINER, and stops that container.
func TestIntegrationReconnectsAfterBrokerRestart(t *testing.T) {
	cfg, queue := baseConfig(t), newQueue(t)
	container := os.Getenv("CHASSIS_TEST_RABBITMQ_CONTAINER")
	if container == "" {
		t.Skip("CHASSIS_TEST_RABBITMQ_CONTAINER not set; run make test-integration")
	}
	docker := func(command string) {
		t.Helper()
		if out, err := exec.CommandContext(context.Background(), "docker", command, container).CombinedOutput(); err != nil {
			t.Fatalf("docker %s %s: %v: %s", command, container, err, out)
		}
	}
	t.Cleanup(func() { docker("start") }) // started again if the test fails midway

	var in inbox
	c := newClient(cfg, rabbitmq.WithSubscription(queue, in.handle))
	stop := start(t, c)
	publish(t, c, queue, "before")
	eventually(t, "the message before the restart", func() bool { return in.payloads()["before"] > 0 })

	docker("stop")
	if err := c.Check(t.Context()); err == nil {
		t.Fatal("Check = nil with the broker stopped")
	}
	err := c.Publish(t.Context(), &brokers.Message{Topic: queue, Payload: []byte("during")})
	if !errors.Is(err, rabbitmq.ErrNotConnected) {
		t.Fatalf("Publish with the broker stopped = %v, want ErrNotConnected", err)
	}
	docker("start")

	deadline := time.Now().Add(90 * time.Second)
	for c.Check(t.Context()) != nil {
		if time.Now().After(deadline) {
			t.Fatal("still unhealthy 90s after the broker started")
		}
		time.Sleep(100 * time.Millisecond)
	}
	publish(t, c, queue, "after")
	eventually(t, "the message after the restart", func() bool { return in.payloads()["after"] > 0 })
	if err := stop(15 * time.Second); err != nil {
		t.Fatal(err)
	}
}
