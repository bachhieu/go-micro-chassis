package rabbitmq

import (
	"context"
	"errors"
	"testing"

	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/bachhieu/go-micro-chassis/brokers"
)

func TestCodecRoundTrip(t *testing.T) {
	p := toPublishing(&brokers.Message{ID: "id-1", Topic: "a", Payload: []byte("x"), Headers: map[string]string{"traceparent": "t"}})
	if p.DeliveryMode != amqp.Persistent {
		t.Fatal("the message is not persistent")
	}
	p.Headers["number"] = int32(7)
	p.Headers["x-death"] = []any{amqp.Table{"queue": "a"}}
	p.Headers[deliveryCountHeader] = int64(2)
	m := fromDelivery(&amqp.Delivery{MessageId: p.MessageId, Headers: p.Headers, Body: p.Body, RoutingKey: "a", Redelivered: true})
	if m.ID != "id-1" || m.Topic != "a" || string(m.Payload) != "x" || m.Delivery != 3 {
		t.Fatalf("message = %+v", m)
	}
	if len(m.Headers) != 2 || m.Header("traceparent") != "t" || m.Header("number") != "7" {
		t.Fatalf("headers = %v, want those of the publisher only", m.Headers)
	}
}

func TestDeliveriesWithoutCount(t *testing.T) {
	if n := deliveries(&amqp.Delivery{}); n != 1 {
		t.Errorf("first delivery = %d, want 1", n)
	}
	if n := deliveries(&amqp.Delivery{Redelivered: true}); n != 0 {
		t.Errorf("redelivery of a classic queue = %d, want 0 (unknown)", n)
	}
}

func TestConfigValidate(t *testing.T) {
	valid := DefaultConfig()
	valid.URLs = []string{"amqp://127.0.0.1:5672"}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	cases := map[string]func(*Config){
		"no urls":               func(c *Config) { c.URLs = nil },
		"url without scheme":    func(c *Config) { c.URLs = []string{"127.0.0.1:5672"} },
		"url with credentials":  func(c *Config) { c.URLs = []string{"amqp://u:p@127.0.0.1"} },
		"url with a vhost":      func(c *Config) { c.URLs = []string{"amqp://127.0.0.1/prod"} },
		"no vhost":              func(c *Config) { c.VHost = "" },
		"connect timeout 0":     func(c *Config) { c.ConnectTimeout = 0 },
		"publish timeout 0":     func(c *Config) { c.PublishTimeout = 0 },
		"heartbeat 0":           func(c *Config) { c.Heartbeat = 0 },
		"unknown exchange type": func(c *Config) { c.ExchangeType = "queue" },
		"unknown queue type":    func(c *Config) { c.QueueType = "stream" },
		"max deliveries 0":      func(c *Config) { c.MaxDeliveries = 0 },
		"concurrency 0":         func(c *Config) { c.Concurrency = 0 },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			c := valid
			mutate(&c)
			if c.Validate() == nil {
				t.Fatal("Validate accepted it")
			}
		})
	}
}

func TestInitRejectsSubscriptions(t *testing.T) {
	handle := func(context.Context, *brokers.Message) error { return nil }
	cfg := DefaultConfig()
	cfg.DeadLetter = "dlq"
	cases := map[string]*Client{
		"empty queue":         New("r", WithConfig(cfg), WithSubscription("", handle)),
		"nil handler":         New("r", WithConfig(cfg), WithSubscription("a", nil)),
		"same queue twice":    New("r", WithConfig(cfg), WithSubscription("a", handle), WithSubscription("a", handle)),
		"dead letter is read": New("r", WithConfig(cfg), WithSubscription("dlq", handle)),
		"keys, no exchange":   New("r", WithConfig(cfg), WithSubscription("a", handle, "a.*")),
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if err := c.initSubscriptions(); err == nil {
				t.Fatal("accepted")
			}
		})
	}
}

func TestLifecycleWithoutConnection(t *testing.T) {
	c := New("r")
	if err := c.Stop(t.Context()); err != nil {
		t.Fatalf("Stop before Init = %v", err)
	}
	if err := c.Check(t.Context()); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("Check = %v, want ErrNotConnected", err)
	}
	if err := c.Publish(t.Context(), &brokers.Message{Topic: "a"}); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("Publish = %v, want ErrNotConnected", err)
	}
	if err := New("r", WithConfig(DefaultConfig())).Init(t.Context()); err == nil {
		t.Fatal("Init accepted a config without urls")
	}
}
