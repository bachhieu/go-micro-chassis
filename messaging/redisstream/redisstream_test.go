package redisstream

import (
	"context"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/bachhieu/go-micro-chassis/messaging"
)

func validConfig() Config {
	cfg := DefaultConfig()
	cfg.Client, cfg.Stream, cfg.Group = "events", "orders", "svc"
	return cfg
}

func TestConfigValidate(t *testing.T) {
	if err := validConfig().Validate(); err != nil {
		t.Fatalf("valid config: %v", err)
	}
	cases := map[string]func(*Config){
		"no stream":             func(c *Config) { c.Stream = "" },
		"no group":              func(c *Config) { c.Group = "" },
		"batch 0":               func(c *Config) { c.Batch = 0 },
		"block 0":               func(c *Config) { c.Block = 0 },
		"claim before handler":  func(c *Config) { c.ClaimIdle, c.HandlerTimeout = time.Second, time.Second },
		"dead letter is stream": func(c *Config) { c.DeadLetter = c.Stream },
		"concurrency 0":         func(c *Config) { c.Concurrency = 0 },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := validConfig()
			mutate(&cfg)
			if cfg.Validate() == nil {
				t.Fatal("Validate accepted it")
			}
		})
	}
	if c := validConfig().withConsumer(); c.Consumer == "" {
		t.Fatal("withConsumer left the name empty")
	}
}

func TestCodecRoundTrip(t *testing.T) {
	in := &messaging.Message{ID: "orig", Topic: "orders", Payload: []byte("body"), Headers: map[string]string{"traceparent": "x"}}
	values := encode(in)
	strs := make(map[string]any, len(values))
	for k, v := range values { // as go-redis reads them back
		if b, ok := v.([]byte); ok {
			v = string(b)
		}
		strs[k] = v
	}
	out := decode("orders", redis.XMessage{ID: "1-0", Values: strs}, 2)
	if out.ID != "1-0" || out.Topic != "orders" || string(out.Payload) != "body" || out.Delivery != 2 {
		t.Fatalf("decode = %+v", out)
	}
	if out.Header("traceparent") != "x" || out.Header(messaging.HeaderMessageID) != "orig" {
		t.Fatalf("headers = %v", out.Headers)
	}
}

func TestStopBeforeStart(t *testing.T) {
	c := NewConsumer("x", func(context.Context, *messaging.Message) error { return nil })
	if err := c.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := c.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := NewPublisher(nil); err == nil {
		t.Fatal("NewPublisher accepted a nil client")
	}
}
