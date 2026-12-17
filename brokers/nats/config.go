package nats

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/bachhieu/go-micro-chassis/brokers"
	"github.com/bachhieu/go-micro-chassis/config"
)

// Section is the config section that holds one section per client, keyed
// by the client name: nats.<name>.
const Section = "nats"

// Values of Config.Start.
const (
	StartEarliest = "earliest"
	StartLatest   = "latest"
)

// Config is the section of a client.
type Config struct {
	// URLs are the server addresses, tried in turn: nats://host:4222,
	// tls://host:4222, ws://host or wss://host.
	URLs []string `koanf:"urls"`
	// Username and Password, or Token, authenticate the client; give the
	// secrets as references such as ${env:NATS_PASSWORD}.
	Username string        `koanf:"username"`
	Password config.Secret `koanf:"password"`
	Token    config.Secret `koanf:"token"`
	// CredentialsFile is the path of a .creds file (JWT and NKey), instead
	// of a username or a token.
	CredentialsFile string `koanf:"credentials_file"`
	// ConnectTimeout bounds the first connection, for each URL, and the
	// check of the stream, in Init.
	ConnectTimeout time.Duration `koanf:"connect_timeout"`
	// PublishTimeout bounds one Publish, whatever its context allows.
	PublishTimeout time.Duration `koanf:"publish_timeout"`
	// JetStream stores the messages and delivers them at least once. false
	// uses core NATS: faster, but a message without a listener, or whose
	// handler did not finish, is lost.
	JetStream bool `koanf:"jetstream"`
	// Group names the service: its replicas split the messages. Required
	// with a JetStream subscription, where it starts the name of the
	// durable consumers; on core NATS it is the queue group, and without it
	// every replica gets every message.
	Group string `koanf:"group"`

	// Stream holds the messages of the subscriptions; JetStream only, as are
	// the settings below. Required with a subscription.
	Stream string `koanf:"stream"`
	// Declare creates the stream, for the subjects of the subscriptions and
	// the dead letter subject, when it is missing. Without it, a missing
	// stream fails Init. A stream that exists is never changed.
	Declare bool `koanf:"declare"`
	// Start is where a new durable consumer starts reading: earliest for
	// the whole stream, latest for the messages added after it is created.
	Start string `koanf:"start"`
	// AckWait is how long the server waits for a message before it delivers
	// it again, when its replica crashed. A running handler extends it.
	AckWait time.Duration `koanf:"ack_wait"`
	// MaxDeliveries dead-letters a message, without running the handler,
	// once it was delivered this many times: a message that keeps crashing
	// its consumer must not crash them all.
	MaxDeliveries int `koanf:"max_deliveries"`

	brokers.ConsumerConfig `koanf:",squash"`
}

// DefaultConfig returns the values a client gets for the keys its section
// does not set: JetStream, 10s connect and 5s publish timeouts, a start at
// the earliest message, a 30s ack wait, a dead letter after 5 deliveries and
// brokers.DefaultConsumerConfig.
func DefaultConfig() Config {
	return Config{
		ConnectTimeout: 10 * time.Second,
		PublishTimeout: 5 * time.Second,
		JetStream:      true,
		Start:          StartEarliest,
		AckWait:        30 * time.Second,
		MaxDeliveries:  5,
		ConsumerConfig: brokers.DefaultConsumerConfig(),
	}
}

// Validate reports a missing or invalid URL or a value out of range.
func (c Config) Validate() error {
	var errs []error
	if len(c.URLs) == 0 {
		errs = append(errs, errors.New("urls is required"))
	}
	for _, s := range c.URLs {
		if err := checkURL(s); err != nil {
			errs = append(errs, err)
		}
	}
	methods := 0
	for _, set := range []bool{c.Username != "", c.Token != "", c.CredentialsFile != ""} {
		if set {
			methods++
		}
	}
	if methods > 1 {
		errs = append(errs, errors.New("set only one of username, token and credentials_file"))
	}
	if c.ConnectTimeout <= 0 || c.PublishTimeout <= 0 {
		errs = append(errs, errors.New("connect_timeout and publish_timeout must be > 0"))
	}
	if c.JetStream {
		errs = append(errs, c.validateJetStream())
	} else if c.Declare {
		errs = append(errs, errors.New("declare needs jetstream"))
	}
	if err := c.ConsumerConfig.Validate(); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func (c Config) validateJetStream() error {
	var errs []error
	if c.Start != StartEarliest && c.Start != StartLatest {
		errs = append(errs, fmt.Errorf("start %q must be earliest or latest", c.Start))
	}
	if c.AckWait < time.Second {
		errs = append(errs, errors.New("ack_wait must be >= 1s"))
	}
	if c.MaxDeliveries < 1 {
		errs = append(errs, errors.New("max_deliveries must be >= 1"))
	}
	if strings.ContainsAny(c.Stream+c.Group, " \t\r\n.*>/\\") {
		errs = append(errs, errors.New(`stream and group must not contain spaces, ".", "*", ">", "/" or "\"`))
	}
	return errors.Join(errs...)
}

func checkURL(s string) error {
	u, err := url.Parse(s)
	if err != nil {
		return errors.New("a url is malformed") // it may hold a password
	}
	switch u.Scheme {
	case "nats", "tls", "ws", "wss":
	default:
		return fmt.Errorf("url %q: scheme must be nats, tls, ws or wss", u.Redacted())
	}
	if u.Host == "" {
		return fmt.Errorf("url %q: no host", u.Redacted())
	}
	if u.User != nil {
		return fmt.Errorf("url %q: give the credentials in username and password", u.Redacted())
	}
	return nil
}
