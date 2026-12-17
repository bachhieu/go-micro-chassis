package kafka

import (
	"context"
	"errors"
	"testing"

	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/bachhieu/go-micro-chassis/brokers"
)

// An offset is marked only when every earlier record is done.
func TestOffsetsMarkOnlyFinishedPrefix(t *testing.T) {
	var marked []int64
	o := newOffsets(func(r *kgo.Record) { marked = append(marked, r.Offset) })
	var recs []*tracked
	for i := range int64(4) {
		recs = append(recs, o.add(&kgo.Record{Topic: "a", Partition: 1, Offset: i}))
	}
	other := o.add(&kgo.Record{Topic: "a", Partition: 2, Offset: 50})

	o.finish(recs[1])
	o.finish(recs[2])
	if len(marked) != 0 {
		t.Fatalf("marked %v while offset 0 is running", marked)
	}
	o.finish(other) // another partition does not wait
	o.finish(recs[0])
	o.finish(recs[3])
	if want := []int64{50, 2, 3}; len(marked) != 3 || marked[0] != want[0] || marked[1] != want[1] || marked[2] != want[2] {
		t.Fatalf("marked %v, want %v", marked, want)
	}
}

// A record of a revoked partition is not marked, even when the partition
// comes back.
func TestOffsetsIgnoreRevokedPartition(t *testing.T) {
	var marked []int64
	o := newOffsets(func(r *kgo.Record) { marked = append(marked, r.Offset) })
	old := o.add(&kgo.Record{Topic: "a", Offset: 7})
	o.revoke(map[string][]int32{"a": {0}, "b": {3}})
	if !o.isRevoked(old) {
		t.Fatal("record not revoked")
	}
	again := o.add(&kgo.Record{Topic: "a", Offset: 7})
	o.finish(old)
	if len(marked) != 0 {
		t.Fatalf("marked %v of the old assignment", marked)
	}
	o.finish(again)
	if o.isRevoked(again) || len(marked) != 1 {
		t.Fatalf("marked %v, want the record of the new assignment", marked)
	}
}

func TestCodecRoundTrip(t *testing.T) {
	in := &brokers.Message{ID: "id-1", Topic: "a", Key: "k", Payload: []byte("x"),
		Headers: map[string]string{"traceparent": "t", brokers.HeaderMessageID: "id-1"}}
	out := fromRecord(toRecord(in))
	if out.ID != "id-1" || out.Topic != "a" || out.Key != "k" || string(out.Payload) != "x" ||
		out.Header("traceparent") != "t" || out.Delivery != 0 {
		t.Fatalf("round trip = %+v", out)
	}
	if r := toRecord(&brokers.Message{Topic: "a"}); r.Key != nil {
		t.Fatalf("key = %q, want nil so that any partition is used", r.Key)
	}
	if m := fromRecord(&kgo.Record{Topic: "a", Partition: 2, Offset: 9}); m.ID != "a-2-9" {
		t.Fatalf("ID of a foreign record = %q", m.ID)
	}
}

func TestConfigValidate(t *testing.T) {
	valid := DefaultConfig()
	valid.Brokers = []string{"127.0.0.1:9092"}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	cases := map[string]func(*Config){
		"no brokers":            func(c *Config) { c.Brokers = nil },
		"broker without port":   func(c *Config) { c.Brokers = []string{"kafka"} },
		"unknown sasl":          func(c *Config) { c.SASL = "gssapi" },
		"sasl without password": func(c *Config) { c.SASL, c.Username = SASLPlain, "u" },
		"username without sasl": func(c *Config) { c.Username = "u" },
		"connect timeout 0":     func(c *Config) { c.ConnectTimeout = 0 },
		"publish timeout 0":     func(c *Config) { c.PublishTimeout = 0 },
		"unknown start":         func(c *Config) { c.Start = "now" },
		"partitions 0":          func(c *Config) { c.Partitions = 0 },
		"replicas 0":            func(c *Config) { c.Replicas = 0 },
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
	cfg.Brokers, cfg.Group, cfg.DeadLetter = []string{"127.0.0.1:1"}, "svc", "dlq"
	noGroup := cfg
	noGroup.Group = ""
	cases := map[string]*Client{
		"no group":            New("k", WithConfig(noGroup), WithSubscription("a", handle)),
		"empty topic":         New("k", WithConfig(cfg), WithSubscription("", handle)),
		"nil handler":         New("k", WithConfig(cfg), WithSubscription("a", nil)),
		"same topic twice":    New("k", WithConfig(cfg), WithSubscription("a", handle), WithSubscription("a", handle)),
		"dead letter is read": New("k", WithConfig(cfg), WithSubscription("dlq", handle)),
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if err := c.Init(t.Context()); err == nil {
				t.Fatal("Init accepted it")
			}
		})
	}
}

func TestLifecycleWithoutConnection(t *testing.T) {
	c := New("k")
	if err := c.Stop(t.Context()); err != nil {
		t.Fatalf("Stop before Init = %v", err)
	}
	if err := c.Check(t.Context()); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("Check = %v, want ErrNotConnected", err)
	}
	if err := c.Publish(t.Context(), &brokers.Message{Topic: "a"}); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("Publish = %v, want ErrNotConnected", err)
	}
	if err := New("k", WithConfig(DefaultConfig())).Init(t.Context()); err == nil {
		t.Fatal("Init accepted a config without brokers")
	}
}
