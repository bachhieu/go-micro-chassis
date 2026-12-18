//go:build integration

package kafka_test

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

	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/attribute"

	"github.com/bachhieu/go-micro-chassis/brokers"
	"github.com/bachhieu/go-micro-chassis/brokers/kafka"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/resilience/retry"
)

// Integration tests run against a real broker: make dev-up, then
// make test-integration. They are skipped when CHASSIS_TEST_KAFKA_BROKERS
// is empty.

func baseConfig(t *testing.T) kafka.Config {
	t.Helper()
	b := os.Getenv("CHASSIS_TEST_KAFKA_BROKERS")
	if b == "" {
		t.Skip("CHASSIS_TEST_KAFKA_BROKERS not set; run make dev-up and make test-integration")
	}
	cfg := kafka.DefaultConfig()
	cfg.Brokers = strings.Split(b, ",")
	cfg.Group = newName()
	cfg.Declare = true
	cfg.HandlerTimeout = 10 * time.Second
	cfg.Retry = retry.Policy{MaxAttempts: 2, InitialInterval: time.Millisecond, MaxInterval: time.Millisecond, Multiplier: 1}
	return cfg
}

func newName() string { return "chassis-it-" + brokers.NewID()[:8] }

// newTopic returns the name of a topic, deleted when the test ends, as is its
// dead letter topic.
func newTopic(t *testing.T) string {
	t.Helper()
	name := newName()
	t.Cleanup(func() {
		client, err := kgo.NewClient(kgo.SeedBrokers(strings.Split(os.Getenv("CHASSIS_TEST_KAFKA_BROKERS"), ",")...))
		if err != nil {
			t.Error(err)
			return
		}
		defer client.Close()
		_, _ = kadm.NewClient(client).DeleteTopics(context.Background(), name, name+".dlq") // some do not exist
	})
	return name
}

func newClient(cfg kafka.Config, opts ...kafka.Option) *kafka.Client {
	return kafka.New("it", append([]kafka.Option{kafka.WithConfig(cfg)}, opts...)...)
}

// start runs client and returns its stop function.
func start(t *testing.T, c *kafka.Client) func(timeout time.Duration) error {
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

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func publish(t *testing.T, c *kafka.Client, topic, payload string) *brokers.Message {
	t.Helper()
	msg := &brokers.Message{Topic: topic, Key: "k-" + payload, Payload: []byte(payload)}
	msg.SetHeader("tenant", "a")
	if err := c.Publish(t.Context(), msg); err != nil {
		t.Fatal(err)
	}
	return msg
}

// The offsets are committed on Stop: the next consumer of the group goes on
// after them.
func TestIntegrationConsumeAndCommit(t *testing.T) {
	cfg, topic := baseConfig(t), newTopic(t)
	var first, second inbox
	c := newClient(cfg, kafka.WithSubscription(topic, first.handle))
	stop := start(t, c)
	if err := c.Check(t.Context()); err != nil {
		t.Fatalf("Check = %v", err)
	}
	sent := publish(t, c, topic, "one")
	eventually(t, "the message", func() bool { return first.payloads()["one"] == 1 })
	if err := stop(15 * time.Second); err != nil {
		t.Fatal(err)
	}
	got := first.msgs[0]
	if got.ID == "" || got.ID != sent.ID || got.Key != "k-one" || got.Header("tenant") != "a" || got.Topic != topic {
		t.Fatalf("received %+v, sent %+v", got, sent)
	}

	c = newClient(cfg, kafka.WithSubscription(topic, second.handle))
	stop = start(t, c)
	publish(t, c, topic, "two")
	eventually(t, "the second message", func() bool { return second.payloads()["two"] == 1 })
	if err := stop(15 * time.Second); err != nil {
		t.Fatal(err)
	}
	if n := second.payloads()["one"]; n != 0 {
		t.Fatalf("the committed message was read again %d times", n)
	}
}

func TestIntegrationFailedMessageGoesToDeadLetter(t *testing.T) {
	cfg, topic := baseConfig(t), newTopic(t)
	cfg.DeadLetter = topic + ".dlq"
	c := newClient(cfg, kafka.WithSubscription(topic, func(context.Context, *brokers.Message) error {
		return errors.New("cannot handle")
	}))
	start(t, c)
	sent := publish(t, c, topic, "bad")

	var dead inbox
	watch := baseConfig(t)
	start(t, newClient(watch, kafka.WithSubscription(cfg.DeadLetter, dead.handle)))
	eventually(t, "the dead letter", func() bool { return dead.payloads()["bad"] == 1 })
	d := dead.msgs[0]
	if d.ID != sent.ID || d.Key != sent.Key || d.Header(brokers.HeaderDeadLetterTopic) != topic ||
		d.Header(brokers.HeaderDeadLetterReason) != "cannot handle" || d.Header("tenant") != "a" {
		t.Fatalf("dead letter = %+v", d)
	}
}

// A message still running at the shutdown deadline is delivered again, also
// when later messages of its partition were done.
func TestIntegrationAbandonedMessageIsRedelivered(t *testing.T) {
	cfg, topic := baseConfig(t), newTopic(t)
	cfg.Concurrency, cfg.Partitions = 2, 1
	var first, second inbox
	blocked := make(chan struct{})
	c := newClient(cfg, kafka.WithSubscription(topic, func(ctx context.Context, m *brokers.Message) error {
		if string(m.Payload) == "slow" {
			close(blocked)
			<-ctx.Done()
			return ctx.Err()
		}
		return first.handle(ctx, m)
	}))
	stop := start(t, c)
	publish(t, c, topic, "slow")
	<-blocked
	publish(t, c, topic, "fast")
	eventually(t, "the fast message", func() bool { return first.payloads()["fast"] == 1 })
	if err := stop(200 * time.Millisecond); err == nil {
		t.Fatal("Stop = nil, want the deadline error of the abandoned handler")
	}

	start(t, newClient(cfg, kafka.WithSubscription(topic, second.handle)))
	eventually(t, "the abandoned message", func() bool { return second.payloads()["slow"] == 1 })
}

// Members of a group split the partitions, and no message is lost while they
// come and go.
func TestIntegrationGroupLosesNothingInRebalance(t *testing.T) {
	cfg, topic := baseConfig(t), newTopic(t)
	cfg.Partitions, cfg.Concurrency = 6, 4
	var a, b inbox
	ca := newClient(cfg, kafka.WithSubscription(topic, a.handle))
	stopA := start(t, ca)
	pub := newClient(baseConfig(t))
	start(t, pub)

	const n = 300
	var stopB func(time.Duration) error
	for i := range n {
		publish(t, pub, topic, fmt.Sprint(i))
		switch i {
		case n / 3:
			stopB = start(t, newClient(cfg, kafka.WithSubscription(topic, b.handle)))
		case 2 * n / 3:
			extra := 0
			eventually(t, "a message for the second member", func() bool {
				extra++ // another key, so that every partition gets some
				publish(t, pub, topic, fmt.Sprint("extra", extra))
				return len(b.payloads()) > 0
			})
			if err := stopA(15 * time.Second); err != nil {
				t.Fatal(err)
			}
		}
	}
	missing := func() (out []string) {
		gotA, gotB := a.payloads(), b.payloads()
		for i := range n {
			if p := fmt.Sprint(i); gotA[p]+gotB[p] == 0 {
				out = append(out, p)
			}
		}
		return out
	}
	eventually(t, "every message", func() bool { return len(missing()) == 0 })
	if err := stopB(15 * time.Second); err != nil {
		t.Fatal(err)
	}
}

func TestIntegrationReportsLag(t *testing.T) {
	cfg, topic := baseConfig(t), newTopic(t)
	cfg.Partitions = 1
	metrics := chassistest.NewMetrics(t)
	release, entered := make(chan struct{}), make(chan struct{}, 10)
	c := newClient(cfg,
		kafka.WithSubscription(topic, func(context.Context, *brokers.Message) error {
			entered <- struct{}{}
			<-release
			return nil
		}),
		kafka.WithProcessorOptions(brokers.WithMeterProvider(metrics.Provider)))
	stop := start(t, c)
	for i := range 3 {
		publish(t, c, topic, fmt.Sprint(i))
	}
	<-entered
	lag := func() float64 {
		v, ok := metrics.Value(t, "chassis.brokers.consumer.lag",
			attribute.String("consumer", "it"),
			attribute.String("messaging.system.name", "kafka"),
			attribute.String("messaging.destination.name", topic))
		if !ok {
			t.Fatal("no lag reported")
		}
		return v
	}
	if got := lag(); got != 3 {
		t.Errorf("lag = %v with one message in progress and two waiting, want 3", got)
	}
	close(release)
	eventually(t, "no lag", func() bool { return lag() == 0 })
	if err := stop(15 * time.Second); err != nil {
		t.Fatal(err)
	}
}

func TestIntegrationMissingTopicFails(t *testing.T) {
	cfg, topic := baseConfig(t), newTopic(t)
	cfg.Declare = false
	var in inbox
	err := newClient(cfg, kafka.WithSubscription(topic, in.handle)).Init(t.Context())
	if err == nil || !strings.Contains(err.Error(), topic+" does not exist") {
		t.Fatalf("Init = %v, want the missing topic", err)
	}

	pub := newClient(cfg)
	start(t, pub)
	if err := pub.Publish(t.Context(), &brokers.Message{Topic: topic, Payload: []byte("x")}); err == nil {
		t.Fatal("Publish to a missing topic succeeded")
	}
}

func TestIntegrationWrongBrokerFailsInit(t *testing.T) {
	cfg := baseConfig(t)
	cfg.Brokers = []string{"127.0.0.1:1"}
	cfg.ConnectTimeout = 500 * time.Millisecond
	c := newClient(cfg)
	if err := c.Init(t.Context()); err == nil {
		t.Fatal("Init connected to a closed port")
	}
	if err := c.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// The broker is stopped and started again while the client runs: the client
// reports it unhealthy, then reconnects by itself, sends what was published
// during the outage and goes on consuming. It needs the name of the broker's
// container in CHASSIS_TEST_KAFKA_CONTAINER, and stops that container.
func TestIntegrationReconnectsAfterBrokerRestart(t *testing.T) {
	cfg, topic := baseConfig(t), newTopic(t)
	container := os.Getenv("CHASSIS_TEST_KAFKA_CONTAINER")
	if container == "" {
		t.Skip("CHASSIS_TEST_KAFKA_CONTAINER not set; run make test-integration")
	}
	docker := func(command string) {
		t.Helper()
		if out, err := exec.CommandContext(context.Background(), "docker", command, container).CombinedOutput(); err != nil {
			t.Fatalf("docker %s %s: %v: %s", command, container, err, out)
		}
	}
	t.Cleanup(func() { docker("start") }) // started again if the test fails midway

	cfg.PublishTimeout = 2 * time.Minute // longer than the outage
	var in inbox
	c := newClient(cfg, kafka.WithSubscription(topic, in.handle))
	stop := start(t, c)
	publish(t, c, topic, "before")
	eventually(t, "the message before the restart", func() bool { return in.payloads()["before"] > 0 })

	docker("stop")
	if err := c.Check(t.Context()); err == nil {
		t.Fatal("Check = nil with the broker stopped")
	}
	during := make(chan error, 1)
	go func() {
		during <- c.Publish(t.Context(), &brokers.Message{Topic: topic, Key: "k-during", Payload: []byte("during")})
	}()
	docker("start")

	deadline := time.Now().Add(90 * time.Second)
	for c.Check(t.Context()) != nil {
		if time.Now().After(deadline) {
			t.Fatal("still unhealthy 90s after the broker started")
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err := <-during; err != nil {
		t.Fatalf("Publish during the outage = %v", err)
	}
	publish(t, c, topic, "after")
	eventually(t, "the messages of and after the outage", func() bool {
		got := in.payloads()
		return got["during"] > 0 && got["after"] > 0
	})
	if err := stop(15 * time.Second); err != nil {
		t.Fatal(err)
	}
}
