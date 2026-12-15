package mqtt

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/eclipse/paho.golang/paho"

	"github.com/bachhieu/go-micro-chassis/messaging"
)

func TestMatchTopic(t *testing.T) {
	cases := []struct {
		filter, topic string
		want          bool
	}{
		{"a/b", "a/b", true},
		{"a/b", "a/c", false},
		{"a/+/c", "a/x/c", true},
		{"a/+/c", "a/x/y", false},
		{"a/+", "a/x/y", false},
		{"a/#", "a/x/y", true},
		{"a/#", "a", true},
		{"#", "a/b", true},
		{"+/b", "$SYS/b", false},
		{"a/b/c", "a/b", false},
	}
	for _, tc := range cases {
		if got := matchTopic(tc.filter, tc.topic); got != tc.want {
			t.Errorf("matchTopic(%q, %q) = %v, want %v", tc.filter, tc.topic, got, tc.want)
		}
	}
}

func TestCodecRoundTrip(t *testing.T) {
	in := &messaging.Message{ID: "id-1", Topic: "a/b", Payload: []byte("x"),
		Headers: map[string]string{"traceparent": "t", messaging.HeaderMessageID: "id-1"}}
	out := fromPacket(toPacket(in, 1))
	if out.ID != "id-1" || out.Topic != "a/b" || string(out.Payload) != "x" || out.Header("traceparent") != "t" || out.Delivery != 0 {
		t.Fatalf("round trip = %+v", out)
	}
	if p := toPacket(in, 1); p.QoS != 1 || p.Retain {
		t.Fatalf("packet = %+v", p)
	}
	if m := fromPacket(&paho.Publish{Topic: "a"}); m.ID != "" || m.Headers != nil {
		t.Fatalf("no properties = %+v", m)
	}
}

func TestConfigValidate(t *testing.T) {
	valid := DefaultConfig()
	valid.URLs = []string{"mqtt://127.0.0.1:1883"}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	cases := map[string]func(*Config){
		"no urls":      func(c *Config) { c.URLs = nil },
		"bad scheme":   func(c *Config) { c.URLs = []string{"http://x:1"} },
		"no host":      func(c *Config) { c.URLs = []string{"mqtt://"} },
		"qos 2":        func(c *Config) { c.QoS = 2 },
		"keep alive 0": func(c *Config) { c.KeepAlive = 0 },
		"expiry < 0":   func(c *Config) { c.SessionExpiry = -time.Second },
		"concurrency":  func(c *Config) { c.Concurrency = 70000 },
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
	if c := valid.withClientID("tele"); c.ClientID == "" {
		t.Fatal("withClientID left it empty")
	}
}

func TestLifecycleWithoutConnection(t *testing.T) {
	c := New("tele")
	if err := c.Stop(context.Background()); err != nil {
		t.Fatalf("Stop before Init = %v", err)
	}
	if err := c.Check(context.Background()); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("Check = %v, want ErrNotConnected", err)
	}
	if err := c.Publish(context.Background(), &messaging.Message{Topic: "a"}); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("Publish = %v, want ErrNotConnected", err)
	}
	bad := New("tele", WithConfig(DefaultConfig()))
	if err := bad.Init(context.Background()); err == nil {
		t.Fatal("Init accepted a config without urls")
	}
}
