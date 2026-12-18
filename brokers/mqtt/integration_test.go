//go:build integration

package mqtt_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"sync"
	"testing"
	"time"

	"github.com/bachhieu/go-micro-chassis/brokers"
	"github.com/bachhieu/go-micro-chassis/brokers/mqtt"
	"github.com/bachhieu/go-micro-chassis/resilience/retry"
)

// Integration tests run against a real broker: make dev-up, then
// make test-integration. They are skipped when CHASSIS_TEST_MQTT_URL is
// empty.

func baseConfig(t *testing.T) mqtt.Config {
	t.Helper()
	u := os.Getenv("CHASSIS_TEST_MQTT_URL")
	if u == "" {
		t.Skip("CHASSIS_TEST_MQTT_URL not set; run make dev-up and make test-integration")
	}
	cfg := mqtt.DefaultConfig()
	cfg.URLs = []string{u}
	cfg.ClientID = "chassis-it-" + brokers.NewID()[:8]
	cfg.HandlerTimeout = time.Second
	cfg.Retry = retry.Policy{MaxAttempts: 2, InitialInterval: time.Millisecond, MaxInterval: time.Millisecond, Multiplier: 1}
	return cfg
}

func prefix() string { return "chassis/it/" + brokers.NewID()[:8] }

// start runs client and returns its stop function.
func start(t *testing.T, c *mqtt.Client) func() error {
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
	stop := sync.OnceValue(func() error {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		return errors.Join(c.Stop(ctx), <-result)
	})
	t.Cleanup(func() { _ = stop() })
	return stop
}

func newClient(cfg mqtt.Config, opts ...mqtt.Option) *mqtt.Client {
	return mqtt.New("it", append([]mqtt.Option{mqtt.WithConfig(cfg)}, opts...)...)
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

func (in *inbox) len() int {
	in.mu.Lock()
	defer in.mu.Unlock()
	return len(in.msgs)
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func publish(t *testing.T, c *mqtt.Client, topic, payload string) *brokers.Message {
	t.Helper()
	msg := &brokers.Message{Topic: topic, Payload: []byte(payload)}
	msg.SetHeader("tenant", "a")
	if err := c.Publish(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	return msg
}

func TestIntegrationPublishAndConsume(t *testing.T) {
	p := prefix()
	var in inbox
	c := newClient(baseConfig(t), mqtt.WithSubscription(p+"/+/events", in.handle))
	stop := start(t, c)
	if err := c.Check(context.Background()); err != nil {
		t.Fatalf("Check = %v", err)
	}

	sent := publish(t, c, p+"/42/events", "hello")
	eventually(t, "the message", func() bool { return in.len() == 1 })
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	got := in.msgs[0]
	if got.ID == "" || got.ID != sent.ID || string(got.Payload) != "hello" || got.Header("tenant") != "a" || got.Topic != p+"/42/events" {
		t.Fatalf("received %+v, sent %+v", got, sent)
	}
}

func TestIntegrationFailedMessageGoesToDeadLetter(t *testing.T) {
	p := prefix()
	var dead inbox
	watcher := newClient(baseConfig(t), mqtt.WithSubscription(p+"/dlq", dead.handle))
	stopWatcher := start(t, watcher)

	cfg := baseConfig(t)
	cfg.DeadLetter = p + "/dlq"
	c := newClient(cfg, mqtt.WithSubscription(p+"/in", func(context.Context, *brokers.Message) error {
		return errors.New("cannot handle")
	}))
	stop := start(t, c)
	sent := publish(t, c, p+"/in", "bad")

	eventually(t, "the dead letter", func() bool { return dead.len() == 1 })
	if err := errors.Join(stop(), stopWatcher()); err != nil {
		t.Fatal(err)
	}
	d := dead.msgs[0]
	if d.ID != sent.ID || string(d.Payload) != "bad" || d.Header(brokers.HeaderDeadLetterTopic) != p+"/in" ||
		d.Header(brokers.HeaderDeadLetterReason) != "cannot handle" || d.Header("tenant") != "a" {
		t.Fatalf("dead letter = %+v", d)
	}
}

// Members of a shared subscription split the messages.
func TestIntegrationSharedSubscription(t *testing.T) {
	p := prefix()
	var a, b inbox
	cfgA, cfgB := baseConfig(t), baseConfig(t)
	cfgA.SharedGroup, cfgB.SharedGroup = "svc", "svc"
	stopA := start(t, newClient(cfgA, mqtt.WithSubscription(p+"/jobs", a.handle)))
	stopB := start(t, newClient(cfgB, mqtt.WithSubscription(p+"/jobs", b.handle)))

	pub := newClient(baseConfig(t))
	stopPub := start(t, pub)
	const n = 20
	for range n {
		publish(t, pub, p+"/jobs", "job")
	}
	eventually(t, "all jobs", func() bool { return a.len()+b.len() == n })
	time.Sleep(200 * time.Millisecond) // no duplicates arrive late
	if err := errors.Join(stopPub(), stopA(), stopB()); err != nil {
		t.Fatal(err)
	}
	if a.len()+b.len() != n || a.len() == 0 || b.len() == 0 {
		t.Fatalf("a got %d, b got %d; want %d split between both", a.len(), b.len(), n)
	}
}

// A message abandoned at the shutdown deadline is not acknowledged: the
// broker sends it again when the same session reconnects.
func TestIntegrationAbandonedMessageIsRedelivered(t *testing.T) {
	p := prefix()
	cfg := baseConfig(t)
	cfg.SessionExpiry = time.Minute
	cfg.HandlerTimeout = 10 * time.Second

	started := make(chan struct{})
	first := newClient(cfg, mqtt.WithSubscription(p+"/work", func(ctx context.Context, _ *brokers.Message) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}))
	if err := first.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	go func() { _ = first.Start(context.Background(), func() {}) }()
	time.Sleep(200 * time.Millisecond) // subscribed
	sent := publish(t, first, p+"/work", "retry me")
	<-started

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := first.Stop(ctx); err == nil {
		t.Fatal("Stop = nil, want the deadline error of the abandoned handler")
	}

	var in inbox
	second := newClient(cfg, mqtt.WithSubscription(p+"/work", in.handle))
	stop := start(t, second)
	eventually(t, "the redelivered message", func() bool { return in.len() == 1 })
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if in.msgs[0].ID != sent.ID {
		t.Fatalf("redelivered %q, want %q", in.msgs[0].ID, sent.ID)
	}
}

func TestIntegrationWrongBrokerFailsInit(t *testing.T) {
	cfg := baseConfig(t)
	cfg.URLs = []string{"mqtt://127.0.0.1:1"}
	cfg.ConnectTimeout = 500 * time.Millisecond
	c := newClient(cfg)
	if err := c.Init(context.Background()); err == nil {
		t.Fatal("Init connected to a closed port")
	}
	if err := c.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// The broker is stopped and started again while the client runs: the client
// reports it unhealthy and refuses to publish, then reconnects by itself,
// subscribes again and goes on consuming. It needs the name of the broker's
// container in CHASSIS_TEST_MQTT_CONTAINER, and stops that container.
func TestIntegrationReconnectsAfterBrokerRestart(t *testing.T) {
	cfg, topic := baseConfig(t), prefix()+"/events"
	container := os.Getenv("CHASSIS_TEST_MQTT_CONTAINER")
	if container == "" {
		t.Skip("CHASSIS_TEST_MQTT_CONTAINER not set; run make test-integration")
	}
	docker := func(command string) {
		t.Helper()
		if out, err := exec.CommandContext(context.Background(), "docker", command, container).CombinedOutput(); err != nil {
			t.Fatalf("docker %s %s: %v: %s", command, container, err, out)
		}
	}
	t.Cleanup(func() { docker("start") }) // started again if the test fails midway

	var in inbox
	c := newClient(cfg, mqtt.WithSubscription(topic, in.handle))
	stop := start(t, c)
	publish(t, c, topic, "before")
	eventually(t, "the message before the restart", func() bool { return in.len() == 1 })

	docker("stop")
	eventually(t, "Check to fail with the broker stopped", func() bool { return c.Check(context.Background()) != nil })
	err := c.Publish(context.Background(), &brokers.Message{Topic: topic, Payload: []byte("during")})
	if !errors.Is(err, mqtt.ErrNotConnected) {
		t.Fatalf("Publish with the broker stopped = %v, want ErrNotConnected", err)
	}
	docker("start")

	deadline := time.Now().Add(90 * time.Second)
	for c.Check(context.Background()) != nil {
		if time.Now().After(deadline) {
			t.Fatal("still unhealthy 90s after the broker started")
		}
		time.Sleep(100 * time.Millisecond)
	}
	publish(t, c, topic, "after")
	eventually(t, "the message after the restart", func() bool { return in.len() == 2 })
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}
