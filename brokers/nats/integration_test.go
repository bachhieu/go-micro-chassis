//go:build integration

package nats_test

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

	natsgo "github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"go.opentelemetry.io/otel/attribute"

	"github.com/bachhieu/go-micro-chassis/brokers"
	"github.com/bachhieu/go-micro-chassis/brokers/nats"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/resilience/retry"
)

// Integration tests run against a real server: make dev-up, then
// make test-integration. They are skipped when CHASSIS_TEST_NATS_URL is
// empty.

func serverURL(t *testing.T) string {
	t.Helper()
	url := os.Getenv("CHASSIS_TEST_NATS_URL")
	if url == "" {
		t.Skip("CHASSIS_TEST_NATS_URL not set; run make dev-up and make test-integration")
	}
	return url
}

// coreConfig returns the config of a client on core NATS.
func coreConfig(t *testing.T) nats.Config {
	t.Helper()
	cfg := nats.DefaultConfig()
	cfg.URLs = []string{serverURL(t)}
	cfg.JetStream = false
	cfg.Group = newName()
	cfg.HandlerTimeout = 10 * time.Second
	cfg.Retry = retry.Policy{MaxAttempts: 2, InitialInterval: time.Millisecond, MaxInterval: time.Millisecond, Multiplier: 1}
	return cfg
}

// baseConfig returns the config of a JetStream client with its own stream,
// deleted when the test ends. The subjects of a test start with the name of
// the stream.
func baseConfig(t *testing.T) nats.Config {
	t.Helper()
	cfg := coreConfig(t)
	cfg.JetStream, cfg.Declare = true, true
	cfg.Stream = newName()
	t.Cleanup(func() { _ = jetStream(t).DeleteStream(context.Background(), cfg.Stream) })
	return cfg
}

// jetStream returns a connection of the test itself.
func jetStream(t *testing.T) jetstream.JetStream {
	t.Helper()
	conn, err := natsgo.Connect(serverURL(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(conn.Close)
	js, err := jetstream.New(conn)
	if err != nil {
		t.Fatal(err)
	}
	return js
}

func newName() string { return "chassis-it-" + brokers.NewID()[:8] }

func newClient(cfg nats.Config, opts ...nats.Option) *nats.Client {
	return nats.New("it", append([]nats.Option{nats.WithConfig(cfg)}, opts...)...)
}

// start runs client and returns its stop function.
func start(t *testing.T, c *nats.Client) func(timeout time.Duration) error {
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

func publish(t *testing.T, c *nats.Client, subject, payload string) *brokers.Message {
	t.Helper()
	msg := &brokers.Message{Topic: subject, Payload: []byte(payload)}
	msg.SetHeader("tenant", "a")
	if err := c.Publish(t.Context(), msg); err != nil {
		t.Fatal(err)
	}
	return msg
}

func TestIntegrationConsumeAndAck(t *testing.T) {
	cfg := baseConfig(t)
	var first, second inbox
	c := newClient(cfg, nats.WithSubscription(cfg.Stream+".*.created", first.handle))
	stop := start(t, c)
	if err := c.Check(t.Context()); err != nil {
		t.Fatalf("Check = %v", err)
	}
	subject := cfg.Stream + ".42.created"
	sent := publish(t, c, subject, "one")
	if err := c.Publish(t.Context(), sent); err != nil { // the stream drops the duplicate
		t.Fatal(err)
	}
	publish(t, c, subject, "two")
	eventually(t, "both messages", func() bool { return len(first.payloads()) == 2 })
	if err := stop(15 * time.Second); err != nil {
		t.Fatal(err)
	}
	if n := first.payloads()["one"]; n != 1 {
		t.Errorf("a message published twice with one ID was handled %d times", n)
	}
	got := first.first()
	if got.ID == "" || got.ID != sent.ID || got.Header("tenant") != "a" || got.Topic != subject || got.Delivery != 1 {
		t.Fatalf("received %+v, sent %+v", got, sent)
	}

	c = newClient(cfg, nats.WithSubscription(cfg.Stream+".*.created", second.handle))
	start(t, c)
	publish(t, c, subject, "three")
	eventually(t, "the third message", func() bool { return second.payloads()["three"] == 1 })
	if len(second.payloads()) != 1 {
		t.Fatalf("acknowledged messages were delivered again: %v", second.payloads())
	}
}

func TestIntegrationFailedMessageGoesToDeadLetter(t *testing.T) {
	cfg := baseConfig(t)
	subject := cfg.Stream + ".a"
	cfg.DeadLetter = cfg.Stream + ".dlq"
	c := newClient(cfg, nats.WithSubscription(subject, func(context.Context, *brokers.Message) error {
		return errors.New("cannot handle")
	}))
	start(t, c)
	sent := publish(t, c, subject, "bad")

	var dead inbox
	watch := cfg
	watch.Group, watch.DeadLetter = newName(), ""
	start(t, newClient(watch, nats.WithSubscription(cfg.DeadLetter, dead.handle)))
	eventually(t, "the dead letter", func() bool { return dead.payloads()["bad"] == 1 })
	d := dead.first()
	if d.ID != sent.ID || d.Header(brokers.HeaderDeadLetterTopic) != subject ||
		d.Header(brokers.HeaderDeadLetterReason) != "cannot handle" || d.Header("tenant") != "a" {
		t.Fatalf("dead letter = %+v", d)
	}
}

func TestIntegrationGroupSplitsMessages(t *testing.T) {
	cfg := baseConfig(t)
	subject := cfg.Stream + ".a"
	var a, b inbox
	ca := newClient(cfg, nats.WithSubscription(subject, a.handle))
	start(t, ca)
	start(t, newClient(cfg, nats.WithSubscription(subject, b.handle)))
	const n = 200
	for i := range n {
		publish(t, ca, subject, fmt.Sprint(i))
	}
	eventually(t, "every message", func() bool { return len(a.payloads())+len(b.payloads()) >= n })
	gotA, gotB := a.payloads(), b.payloads()
	if len(gotA) == 0 || len(gotB) == 0 {
		t.Fatalf("one member got everything: %d and %d", len(gotA), len(gotB))
	}
	for i := range n {
		if p := fmt.Sprint(i); gotA[p]+gotB[p] != 1 {
			t.Errorf("message %s handled %d times", p, gotA[p]+gotB[p])
		}
	}
}

// A message still running at the shutdown deadline is delivered again at
// once, not after AckWait.
func TestIntegrationAbandonedMessageIsRedelivered(t *testing.T) {
	cfg := baseConfig(t)
	cfg.AckWait = time.Hour
	subject := cfg.Stream + ".a"
	blocked := make(chan struct{})
	c := newClient(cfg, nats.WithSubscription(subject, func(ctx context.Context, _ *brokers.Message) error {
		close(blocked)
		<-ctx.Done()
		return ctx.Err()
	}))
	stop := start(t, c)
	publish(t, c, subject, "slow")
	<-blocked
	if err := stop(200 * time.Millisecond); err == nil {
		t.Fatal("Stop = nil, want the deadline error of the abandoned handler")
	}

	var second inbox
	start(t, newClient(cfg, nats.WithSubscription(subject, second.handle)))
	eventually(t, "the abandoned message", func() bool { return second.payloads()["slow"] == 1 })
	if d := second.first().Delivery; d != 2 {
		t.Errorf("Delivery = %d, want 2", d)
	}
}

// A handler that takes longer than AckWait keeps its message.
func TestIntegrationSlowHandlerKeepsMessage(t *testing.T) {
	cfg := baseConfig(t)
	cfg.AckWait = time.Second
	subject := cfg.Stream + ".a"
	var in inbox
	c := newClient(cfg, nats.WithSubscription(subject, func(ctx context.Context, m *brokers.Message) error {
		time.Sleep(3 * time.Second)
		return in.handle(ctx, m)
	}))
	stop := start(t, c)
	publish(t, c, subject, "slow")
	eventually(t, "the message", func() bool { return in.payloads()["slow"] > 0 })
	if err := stop(15 * time.Second); err != nil {
		t.Fatal(err)
	}
	if n := in.payloads()["slow"]; n != 1 {
		t.Fatalf("handled %d times, want 1", n)
	}
}

// A message that was delivered too often, as after crashes, goes to the dead
// letter subject without the handler.
func TestIntegrationPoisonMessageIsNotHandled(t *testing.T) {
	cfg := baseConfig(t)
	cfg.MaxDeliveries = 1
	subject := cfg.Stream + ".a"
	cfg.DeadLetter = cfg.Stream + ".dlq"
	var in inbox
	c := newClient(cfg, nats.WithSubscription(subject, in.handle))
	if err := c.Init(t.Context()); err != nil { // creates the stream and the consumer
		t.Fatal(err)
	}
	publish(t, c, subject, "poison")
	js := jetStream(t)
	durable := cfg.Group + "-" + strings.ReplaceAll(subject, ".", "_")
	consumer, err := js.Consumer(t.Context(), cfg.Stream, durable)
	if err != nil {
		t.Fatal(err)
	}
	m, err := consumer.Next()
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Nak(); err != nil { // the first delivery
		t.Fatal(err)
	}
	if err := c.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}

	start(t, newClient(cfg, nats.WithSubscription(subject, in.handle)))
	stream, err := js.Stream(t.Context(), cfg.Stream)
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the dead letter", func() bool {
		dead, err := stream.GetLastMsgForSubject(t.Context(), cfg.DeadLetter)
		return err == nil && string(dead.Data) == "poison"
	})
	if n := len(in.payloads()); n != 0 {
		t.Fatal("the handler ran")
	}
}

// The consumer is created again when somebody deletes it.
func TestIntegrationDeletedConsumerComesBack(t *testing.T) {
	cfg := baseConfig(t)
	subject := cfg.Stream + ".a"
	var in inbox
	c := newClient(cfg, nats.WithSubscription(subject, in.handle))
	start(t, c)
	publish(t, c, subject, "one")
	eventually(t, "the first message", func() bool { return in.payloads()["one"] == 1 })
	if err := jetStream(t).DeleteConsumer(t.Context(), cfg.Stream,
		cfg.Group+"-"+strings.ReplaceAll(subject, ".", "_")); err != nil {
		t.Fatal(err)
	}
	publish(t, c, subject, "two")
	eventually(t, "the second message", func() bool { return in.payloads()["two"] == 1 })
	eventually(t, "a healthy check", func() bool { return c.Check(t.Context()) == nil })
}

func TestIntegrationReportsBacklog(t *testing.T) {
	cfg := baseConfig(t)
	cfg.Concurrency = 1
	subject := cfg.Stream + ".a"
	metrics := chassistest.NewMetrics(t)
	release, entered := make(chan struct{}), make(chan struct{}, 10)
	c := newClient(cfg,
		nats.WithSubscription(subject, func(context.Context, *brokers.Message) error {
			entered <- struct{}{}
			<-release
			return nil
		}),
		nats.WithProcessorOptions(brokers.WithMeterProvider(metrics.Provider)))
	stop := start(t, c)
	for i := range 4 {
		publish(t, c, subject, fmt.Sprint(i))
	}
	<-entered
	read := func(name string) float64 {
		v, ok := metrics.Value(t, name,
			attribute.String("consumer", "it"),
			attribute.String("messaging.system.name", "nats"),
			attribute.String("messaging.destination.name", subject))
		if !ok {
			t.Fatalf("no %s reported", name)
		}
		return v
	}
	eventually(t, "4 messages in lag and pending", func() bool {
		lag, pending := read("chassis.brokers.consumer.lag"), read("chassis.brokers.consumer.pending")
		return lag > 0 && pending > 0 && lag+pending == 4
	})
	close(release)
	eventually(t, "no backlog", func() bool {
		return read("chassis.brokers.consumer.lag")+read("chassis.brokers.consumer.pending") == 0
	})
	if err := stop(15 * time.Second); err != nil {
		t.Fatal(err)
	}
}

func TestIntegrationMissingStreamFails(t *testing.T) {
	cfg := baseConfig(t)
	cfg.Declare = false
	var in inbox
	err := newClient(cfg, nats.WithSubscription(cfg.Stream+".a", in.handle)).Init(t.Context())
	if err == nil || !strings.Contains(err.Error(), cfg.Stream+" does not exist") {
		t.Fatalf("Init = %v, want the missing stream", err)
	}

	pub := newClient(cfg)
	start(t, pub)
	if err := pub.Publish(t.Context(), &brokers.Message{Topic: cfg.Stream + ".a", Payload: []byte("x")}); err == nil {
		t.Fatal("Publish to a subject without a stream succeeded")
	}
}

// A stream that exists is not changed: a subject it does not hold fails
// Init.
func TestIntegrationStreamWithoutSubjectFails(t *testing.T) {
	cfg := baseConfig(t)
	if _, err := jetStream(t).CreateStream(t.Context(), jetstream.StreamConfig{
		Name: cfg.Stream, Subjects: []string{cfg.Stream + ".other"},
	}); err != nil {
		t.Fatal(err)
	}
	var in inbox
	err := newClient(cfg, nats.WithSubscription(cfg.Stream+".a", in.handle)).Init(t.Context())
	if err == nil || !strings.Contains(err.Error(), "does not hold the subject") {
		t.Fatalf("Init = %v, want the missing subject", err)
	}
}

func TestIntegrationWrongURLFailsInit(t *testing.T) {
	cfg := baseConfig(t)
	cfg.URLs = []string{"nats://127.0.0.1:1"}
	cfg.ConnectTimeout = 500 * time.Millisecond
	c := newClient(cfg)
	if err := c.Init(t.Context()); err == nil {
		t.Fatal("Init connected to a closed port")
	}
	if err := c.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// On core NATS a queue group splits the messages, without a group every
// client gets them, and Stop handles what was received.
func TestIntegrationCoreDelivers(t *testing.T) {
	cfg := coreConfig(t)
	subject := newName()
	everyone := cfg
	everyone.Group = ""
	var a, b, all inbox
	slow := func(in *inbox) brokers.Handler {
		return func(ctx context.Context, m *brokers.Message) error {
			time.Sleep(5 * time.Millisecond)
			return in.handle(ctx, m)
		}
	}
	stopA := start(t, newClient(cfg, nats.WithSubscription(subject, slow(&a))))
	stopB := start(t, newClient(cfg, nats.WithSubscription(subject, slow(&b))))
	stopAll := start(t, newClient(everyone, nats.WithSubscription(subject, slow(&all))))
	pub := newClient(cfg)
	start(t, pub)
	const n = 200
	for i := range n {
		publish(t, pub, subject, fmt.Sprint(i))
	}
	for _, stop := range []func(time.Duration) error{stopA, stopB, stopAll} {
		if err := stop(15 * time.Second); err != nil {
			t.Fatal(err)
		}
	}
	if len(all.payloads()) != n {
		t.Errorf("the client without a group got %d of %d messages", len(all.payloads()), n)
	}
	gotA, gotB := a.payloads(), b.payloads()
	if len(gotA) == 0 || len(gotB) == 0 || len(gotA)+len(gotB) != n {
		t.Errorf("the group got %d and %d messages, want %d split in two", len(gotA), len(gotB), n)
	}
}

func TestIntegrationCoreDeadLetter(t *testing.T) {
	cfg := coreConfig(t)
	subject := newName()
	cfg.DeadLetter = subject + ".dlq"
	var dead inbox
	watch := coreConfig(t)
	start(t, newClient(watch, nats.WithSubscription(cfg.DeadLetter, dead.handle)))
	c := newClient(cfg, nats.WithSubscription(subject, func(context.Context, *brokers.Message) error {
		return errors.New("cannot handle")
	}))
	start(t, c)
	publish(t, c, subject, "bad")
	eventually(t, "the dead letter", func() bool { return dead.payloads()["bad"] == 1 })
}

// The server is stopped and started again while the client runs: the client
// reports it unhealthy and refuses to publish, then reconnects by itself and
// goes on consuming, on JetStream and on core NATS. It needs the name of the
// server's container in CHASSIS_TEST_NATS_CONTAINER, and stops that
// container.
func TestIntegrationReconnectsAfterServerRestart(t *testing.T) {
	serverURL(t)
	container := os.Getenv("CHASSIS_TEST_NATS_CONTAINER")
	if container == "" {
		t.Skip("CHASSIS_TEST_NATS_CONTAINER not set; run make test-integration")
	}
	docker := func(t *testing.T, command string) {
		t.Helper()
		if out, err := exec.CommandContext(context.Background(), "docker", command, container).CombinedOutput(); err != nil {
			t.Fatalf("docker %s %s: %v: %s", command, container, err, out)
		}
	}
	t.Cleanup(func() { docker(t, "start") }) // started again if the test fails midway

	for _, js := range []bool{true, false} {
		t.Run(fmt.Sprintf("jetstream=%v", js), func(t *testing.T) {
			cfg, subject := coreConfig(t), newName()
			if js {
				cfg = baseConfig(t)
				subject = cfg.Stream + ".a"
			}
			var in inbox
			c := newClient(cfg, nats.WithSubscription(subject, in.handle))
			stop := start(t, c)
			publish(t, c, subject, "before")
			eventually(t, "the message before the restart", func() bool { return in.payloads()["before"] > 0 })

			docker(t, "stop")
			if err := c.Check(t.Context()); err == nil {
				t.Fatal("Check = nil with the server stopped")
			}
			err := c.Publish(t.Context(), &brokers.Message{Topic: subject, Payload: []byte("during")})
			if !errors.Is(err, nats.ErrNotConnected) {
				t.Fatalf("Publish with the server stopped = %v, want ErrNotConnected", err)
			}
			docker(t, "start")

			deadline := time.Now().Add(90 * time.Second)
			for c.Check(t.Context()) != nil {
				if time.Now().After(deadline) {
					t.Fatal("still unhealthy 90s after the server started")
				}
				time.Sleep(100 * time.Millisecond)
			}
			publish(t, c, subject, "after")
			eventually(t, "the message after the restart", func() bool { return in.payloads()["after"] > 0 })
			if err := stop(15 * time.Second); err != nil {
				t.Fatal(err)
			}
		})
	}
}
