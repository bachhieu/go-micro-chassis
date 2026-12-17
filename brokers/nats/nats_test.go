package nats

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/bachhieu/go-micro-chassis/brokers"
)

func TestCoversFollowsWildcards(t *testing.T) {
	cases := []struct {
		filter, subject string
		want            bool
	}{
		{"a.b", "a.b", true},
		{"a.b", "a.c", false},
		{"a.b", "a.b.c", false},
		{"a.*", "a.b", true},
		{"a.*", "a.b.c", false},
		{"a.*", "a.>", false},
		{"a.>", "a.b.c", true},
		{"a.>", "a.*", true},
		{"a.>", "a", false},
		{">", "a.b", true},
		{"a.b", "a.*", false},
	}
	for _, c := range cases {
		if got := covers(c.filter, c.subject); got != c.want {
			t.Errorf("covers(%q, %q) = %v, want %v", c.filter, c.subject, got, c.want)
		}
	}
}

func TestStreamSubjectsDoNotOverlap(t *testing.T) {
	got := streamSubjects([]string{"a.b", "a.>", "c", "c", "a.*"})
	if want := []string{"a.>", "c"}; !slices.Equal(got, want) {
		t.Fatalf("subjects = %v, want %v", got, want)
	}
}

func TestCodecRoundTrip(t *testing.T) {
	m := toMsg(&brokers.Message{Topic: "a.b", Payload: []byte("x"),
		Headers: map[string]string{"traceparent": "t", brokers.HeaderMessageID: "id-1"}})
	m.Header.Set(nats.MsgIdHdr, "dedupe")
	out := fromMsg(m.Subject, m.Data, m.Header)
	if out.ID != "id-1" || out.Topic != "a.b" || string(out.Payload) != "x" || out.Header("traceparent") != "t" {
		t.Fatalf("round trip = %+v", out)
	}
	if v := out.Header(nats.MsgIdHdr); v != "" {
		t.Fatalf("reserved header kept: %q", v)
	}
	if out = fromMsg("a", nil, nats.Header{nats.MsgIdHdr: {"foreign"}}); out.ID != "foreign" {
		t.Fatalf("ID of a foreign message = %q", out.ID)
	}
}

func TestConfigValidate(t *testing.T) {
	valid := DefaultConfig()
	valid.URLs = []string{"nats://127.0.0.1:4222"}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	cases := map[string]func(*Config){
		"no urls":              func(c *Config) { c.URLs = nil },
		"url without scheme":   func(c *Config) { c.URLs = []string{"127.0.0.1:4222"} },
		"url with credentials": func(c *Config) { c.URLs = []string{"nats://u:p@127.0.0.1"} },
		"two credentials":      func(c *Config) { c.Username, c.Token = "u", "t" },
		"connect timeout 0":    func(c *Config) { c.ConnectTimeout = 0 },
		"publish timeout 0":    func(c *Config) { c.PublishTimeout = 0 },
		"unknown start":        func(c *Config) { c.Start = "now" },
		"short ack wait":       func(c *Config) { c.AckWait = time.Millisecond },
		"max deliveries 0":     func(c *Config) { c.MaxDeliveries = 0 },
		"group with a dot":     func(c *Config) { c.Group = "a.b" },
		"declare on core NATS": func(c *Config) { c.JetStream, c.Declare = false, true },
		"concurrency 0":        func(c *Config) { c.Concurrency = 0 },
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
	cfg.URLs, cfg.Stream, cfg.Group = []string{"nats://127.0.0.1:1"}, "s", "svc"
	cfg.DeadLetter = "dlq.a"
	noGroup, noStream := cfg, cfg
	noGroup.Group, noStream.Stream = "", ""
	cases := map[string]*Client{
		"no group":            New("n", WithConfig(noGroup), WithSubscription("a", handle)),
		"no stream":           New("n", WithConfig(noStream), WithSubscription("a", handle)),
		"empty subject":       New("n", WithConfig(cfg), WithSubscription("", handle)),
		"nil handler":         New("n", WithConfig(cfg), WithSubscription("a", nil)),
		"same consumer":       New("n", WithConfig(cfg), WithSubscription("a.b", handle), WithSubscription("a_b", handle)),
		"dead letter is read": New("n", WithConfig(cfg), WithSubscription("dlq.>", handle)),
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
	c := New("n")
	if err := c.Stop(t.Context()); err != nil {
		t.Fatalf("Stop before Init = %v", err)
	}
	if err := c.Check(t.Context()); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("Check = %v, want ErrNotConnected", err)
	}
	if err := c.Publish(t.Context(), &brokers.Message{Topic: "a"}); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("Publish = %v, want ErrNotConnected", err)
	}
	if err := New("n", WithConfig(DefaultConfig())).Init(t.Context()); err == nil {
		t.Fatal("Init accepted a config without urls")
	}
}
