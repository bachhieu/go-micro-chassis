//go:build integration

package redisstream_test

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"go.opentelemetry.io/otel/attribute"

	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/logger"
	"github.com/bachhieu/go-micro-chassis/messaging"
	"github.com/bachhieu/go-micro-chassis/messaging/redisstream"
	"github.com/bachhieu/go-micro-chassis/resilience/retry"
)

// Integration tests run against a real server: make dev-up, then
// make test-integration. They are skipped when CHASSIS_TEST_REDIS_ADDR is
// empty.

func client(t *testing.T) redis.UniversalClient {
	t.Helper()
	addr := os.Getenv("CHASSIS_TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("CHASSIS_TEST_REDIS_ADDR not set; run make dev-up and make test-integration")
	}
	c := redis.NewClient(&redis.Options{Addr: addr, Password: os.Getenv("CHASSIS_TEST_REDIS_PASSWORD")})
	t.Cleanup(func() { _ = c.Close() })
	return c
}

type fixture struct {
	t      *testing.T
	client redis.UniversalClient
	stream string
	dlq    string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	c := client(t)
	stream := "chassis:it:" + messaging.NewID()[:8]
	f := &fixture{t: t, client: c, stream: stream, dlq: stream + ":dlq"}
	t.Cleanup(func() { c.Del(context.Background(), f.stream, f.dlq) })
	return f
}

func (f *fixture) config() redisstream.Config {
	cfg := redisstream.DefaultConfig()
	cfg.Client, cfg.Stream, cfg.Group, cfg.Consumer = "events", f.stream, "svc", "member-1"
	cfg.StartID = "0"
	cfg.Block = 100 * time.Millisecond
	cfg.HandlerTimeout = time.Second
	cfg.ClaimIdle = 2 * time.Second
	cfg.DeadLetter = f.dlq
	cfg.Retry = retry.Policy{MaxAttempts: 2, InitialInterval: time.Millisecond, MaxInterval: time.Millisecond, Multiplier: 1}
	return cfg
}

// start runs c and returns its stop function.
func start(t *testing.T, c *redisstream.Consumer) func() error {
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

// run starts a consumer with cfg and returns its stop function.
func (f *fixture) run(cfg redisstream.Config, h messaging.Handler) func() error {
	f.t.Helper()
	c := redisstream.NewConsumer("events", h, redisstream.WithConfig(cfg),
		redisstream.WithClient(f.client), redisstream.WithLogger(logger.Nop()))
	return start(f.t, c)
}

func (f *fixture) publish(payload string) *messaging.Message {
	f.t.Helper()
	pub, err := redisstream.NewPublisher(f.client)
	if err != nil {
		f.t.Fatal(err)
	}
	msg := &messaging.Message{Topic: f.stream, Payload: []byte(payload)}
	msg.SetHeader("tenant", "a")
	if err := pub.Publish(context.Background(), msg); err != nil {
		f.t.Fatal(err)
	}
	return msg
}

func (f *fixture) pending() int64 {
	f.t.Helper()
	p, err := f.client.XPending(context.Background(), f.stream, "svc").Result()
	if err != nil {
		f.t.Fatal(err)
	}
	return p.Count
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

type received struct {
	mu   sync.Mutex
	msgs []*messaging.Message
}

func (r *received) handle(_ context.Context, m *messaging.Message) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.msgs = append(r.msgs, m)
	return nil
}

func (r *received) len() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.msgs)
}

func TestIntegrationConsumeAndAck(t *testing.T) {
	f := newFixture(t)
	var r received
	stop := f.run(f.config(), r.handle)
	sent := []*messaging.Message{f.publish("a"), f.publish("b"), f.publish("c")}

	eventually(t, "3 messages", func() bool { return r.len() == 3 })
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	for i, m := range r.msgs {
		if m.ID != sent[i].ID || string(m.Payload) != string(sent[i].Payload) || m.Header("tenant") != "a" || m.Delivery != 1 {
			t.Fatalf("message %d = %+v, want %+v", i, m, sent[i])
		}
	}
	if n := f.pending(); n != 0 {
		t.Fatalf("%d entries pending, want all acknowledged", n)
	}
}

func TestIntegrationFailedMessageGoesToDeadLetter(t *testing.T) {
	f := newFixture(t)
	calls := 0
	var mu sync.Mutex
	stop := f.run(f.config(), func(context.Context, *messaging.Message) error {
		mu.Lock()
		calls++
		mu.Unlock()
		return errors.New("cannot handle")
	})
	sent := f.publish("bad")

	var dead []redis.XMessage
	eventually(t, "the dead letter", func() bool {
		dead, _ = f.client.XRange(context.Background(), f.dlq, "-", "+").Result()
		return len(dead) == 1
	})
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	v := dead[0].Values
	if v["payload"] != "bad" || v["h:"+messaging.HeaderMessageID] != sent.ID ||
		v["h:"+messaging.HeaderDeadLetterTopic] != f.stream || v["h:"+messaging.HeaderDeadLetterReason] != "cannot handle" ||
		v["h:tenant"] != "a" {
		t.Fatalf("dead letter = %v", v)
	}
	if calls != 2 {
		t.Fatalf("handler called %d times, want 2 (max_attempts)", calls)
	}
	if n := f.pending(); n != 0 {
		t.Fatalf("%d entries pending, want the dead-lettered one acknowledged", n)
	}
}

// A replica that read an entry and died leaves it pending; another one
// claims it after claim_idle.
func TestIntegrationClaimsEntryOfDeadConsumer(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if err := f.client.XGroupCreateMkStream(ctx, f.stream, "svc", "0").Err(); err != nil {
		t.Fatal(err)
	}
	sent := f.publish("orphan")
	if err := f.client.XReadGroup(ctx, &redis.XReadGroupArgs{
		Group: "svc", Consumer: "dead-member", Streams: []string{f.stream, ">"}, Count: 1,
	}).Err(); err != nil {
		t.Fatal(err)
	}

	cfg := f.config()
	cfg.ClaimIdle, cfg.HandlerTimeout = 200*time.Millisecond, 100*time.Millisecond
	var r received
	stop := f.run(cfg, r.handle)
	eventually(t, "the claimed message", func() bool { return r.len() == 1 })
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if m := r.msgs[0]; m.ID != sent.ID || m.Delivery != 2 {
		t.Fatalf("claimed = %+v, want %s on delivery 2", m, sent.ID)
	}
	if n := f.pending(); n != 0 {
		t.Fatalf("%d entries pending", n)
	}
}

// An entry delivered more than max_deliveries times goes to the dead
// letter stream without running the handler.
func TestIntegrationPoisonMessage(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if err := f.client.XGroupCreateMkStream(ctx, f.stream, "svc", "0").Err(); err != nil {
		t.Fatal(err)
	}
	sent := f.publish("poison")
	f.client.XReadGroup(ctx, &redis.XReadGroupArgs{Group: "svc", Consumer: "crasher", Streams: []string{f.stream, ">"}})
	for range 2 { // two more crashed deliveries
		f.client.XClaim(ctx, &redis.XClaimArgs{Stream: f.stream, Group: "svc", Consumer: "crasher", Messages: []string{sent.ID}})
	}

	cfg := f.config()
	cfg.ClaimIdle, cfg.HandlerTimeout, cfg.MaxDeliveries = 50*time.Millisecond, 10*time.Millisecond, 3
	var r received
	stop := f.run(cfg, r.handle)
	eventually(t, "the dead letter", func() bool {
		n, _ := f.client.XLen(ctx, f.dlq).Result()
		return n == 1
	})
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if r.len() != 0 {
		t.Fatal("the handler ran on a poison message")
	}
}

// Stop waits for the handler in flight and acknowledges its message.
func TestIntegrationStopWaitsForHandler(t *testing.T) {
	f := newFixture(t)
	started, release := make(chan struct{}), make(chan struct{})
	stop := f.run(f.config(), func(context.Context, *messaging.Message) error {
		close(started)
		<-release
		return nil
	})
	f.publish("slow")
	<-started

	stopped := make(chan error)
	go func() { stopped <- stop() }()
	select {
	case err := <-stopped:
		t.Fatalf("Stop returned (%v) while a handler was running", err)
	case <-time.After(300 * time.Millisecond):
	}
	close(release)
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	if n := f.pending(); n != 0 {
		t.Fatalf("%d entries pending, want the message acknowledged", n)
	}
}

func TestIntegrationReportsBacklog(t *testing.T) {
	f := newFixture(t)
	for range 3 {
		f.publish("queued")
	}
	metrics := chassistest.NewMetrics(t)
	cfg := f.config()
	cfg.Batch, cfg.Concurrency = 1, 1
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	c := redisstream.NewConsumer("events", func(ctx context.Context, _ *messaging.Message) error {
		once.Do(func() { close(started) })
		select {
		case <-release:
		case <-ctx.Done():
		}
		return nil
	}, redisstream.WithConfig(cfg), redisstream.WithClient(f.client), redisstream.WithLogger(logger.Nop()),
		redisstream.WithProcessorOptions(messaging.WithMeterProvider(metrics.Provider)))
	stop := start(t, c)
	<-started

	attrs := []attribute.KeyValue{
		attribute.String("consumer", "events"),
		attribute.String("messaging.system.name", "redis"),
		attribute.String("messaging.destination.name", f.stream),
	}
	read := func(name string) float64 {
		t.Helper()
		v, ok := metrics.Value(t, name, attrs...)
		if !ok {
			t.Fatalf("no %s reported", name)
		}
		return v
	}
	// Each read is its own query, and the consumer may fetch an entry in
	// between: read again until the lag, which only shrinks, is stable.
	lag := read("chassis.messaging.consumer.lag")
	var pending float64
	for {
		pending = read("chassis.messaging.consumer.pending")
		again := read("chassis.messaging.consumer.lag")
		if again == lag {
			break
		}
		lag = again
	}
	if pending < 1 {
		t.Fatalf("pending = %v, want >= 1 while a handler holds an entry", pending)
	}
	if lag+pending != 3 {
		t.Errorf("lag %v + pending %v, want 3 entries in all", lag, pending)
	}

	close(release)
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}
