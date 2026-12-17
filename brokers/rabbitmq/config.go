package rabbitmq

import (
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/bachhieu/go-micro-chassis/brokers"
	"github.com/bachhieu/go-micro-chassis/config"
)

// Section is the config section that holds one section per client, keyed
// by the client name: rabbitmq.<name>.
const Section = "rabbitmq"

// Values of Config.QueueType.
const (
	QueueQuorum  = "quorum"
	QueueClassic = "classic"
)

// Config is the section of a client.
type Config struct {
	// URLs are the addresses of the nodes, tried in turn: amqp://host:5672
	// or amqps://host:5671.
	URLs []string `koanf:"urls"`
	// Username and Password authenticate the client; give the password as a
	// reference such as ${env:RABBITMQ_PASSWORD}.
	Username string        `koanf:"username"`
	Password config.Secret `koanf:"password"`
	// VHost is the virtual host.
	VHost string `koanf:"vhost"`
	// ConnectTimeout bounds one connection attempt, and the check of the
	// queues in Init.
	ConnectTimeout time.Duration `koanf:"connect_timeout"`
	// PublishTimeout bounds one Publish, whatever its context allows.
	PublishTimeout time.Duration `koanf:"publish_timeout"`
	// Heartbeat is how often the two sides show that they are alive; a dead
	// connection is noticed after about two of them.
	Heartbeat time.Duration `koanf:"heartbeat"`

	// Exchange is where Publish sends messages, with the topic as routing
	// key. Empty means the default exchange: the topic is a queue name.
	Exchange string `koanf:"exchange"`
	// Mandatory makes Publish fail when no queue gets the message. Set it to
	// false for events that may have no listener.
	Mandatory bool `koanf:"mandatory"`
	// Declare creates the exchange, the queues of the subscriptions with
	// their bindings, and the dead letter queue, when they are missing.
	// Without it, a missing one fails Init. An exchange or a queue that
	// exists is never changed, but its missing bindings are added.
	Declare bool `koanf:"declare"`
	// ExchangeType is the type of the exchange Declare creates: topic,
	// direct, fanout or headers.
	ExchangeType string `koanf:"exchange_type"`
	// QueueType is the type of the queues Declare creates: quorum
	// (replicated) or classic.
	QueueType string `koanf:"queue_type"`
	// MaxDeliveries dead-letters a message, without running the handler,
	// once it was delivered this many times: a message that keeps crashing
	// its consumer must not crash them all. Only quorum queues count the
	// deliveries. Keep it below the delivery-limit of the queue (20 by
	// default), past which the broker drops the message.
	MaxDeliveries int `koanf:"max_deliveries"`

	brokers.ConsumerConfig `koanf:",squash"`
}

// DefaultConfig returns the values a client gets for the keys its section
// does not set: the virtual host "/", 10s connect and publish timeouts, a
// 10s heartbeat, the default exchange, mandatory messages, quorum queues, a
// dead letter after 5 deliveries and brokers.DefaultConsumerConfig.
func DefaultConfig() Config {
	return Config{
		VHost:          "/",
		ConnectTimeout: 10 * time.Second,
		PublishTimeout: 10 * time.Second,
		Heartbeat:      10 * time.Second,
		Mandatory:      true,
		ExchangeType:   "topic",
		QueueType:      QueueQuorum,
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
	if c.VHost == "" {
		errs = append(errs, errors.New("vhost is required"))
	}
	if c.ConnectTimeout <= 0 || c.PublishTimeout <= 0 {
		errs = append(errs, errors.New("connect_timeout and publish_timeout must be > 0"))
	}
	if c.Heartbeat < time.Second {
		errs = append(errs, errors.New("heartbeat must be >= 1s"))
	}
	switch c.ExchangeType {
	case "topic", "direct", "fanout", "headers":
	default:
		errs = append(errs, fmt.Errorf("exchange_type %q must be topic, direct, fanout or headers", c.ExchangeType))
	}
	if c.QueueType != QueueQuorum && c.QueueType != QueueClassic {
		errs = append(errs, fmt.Errorf("queue_type %q must be quorum or classic", c.QueueType))
	}
	if c.MaxDeliveries < 1 {
		errs = append(errs, errors.New("max_deliveries must be >= 1"))
	}
	if err := c.ConsumerConfig.Validate(); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func checkURL(s string) error {
	u, err := url.Parse(s)
	if err != nil {
		return errors.New("a url is malformed") // it may hold a password
	}
	switch {
	case u.Scheme != "amqp" && u.Scheme != "amqps":
		return fmt.Errorf("url %q: scheme must be amqp or amqps", u.Redacted())
	case u.Hostname() == "":
		return fmt.Errorf("url %q: no host", u.Redacted())
	case u.User != nil:
		return fmt.Errorf("url %q: give the credentials in username and password", u.Redacted())
	case u.Path != "" || u.RawQuery != "":
		return fmt.Errorf("url %q: only a host and a port; the virtual host goes in vhost", u.Redacted())
	}
	return nil
}
