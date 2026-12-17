package kafka

import (
	"errors"
	"fmt"
	"net"
	"slices"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/sasl"
	"github.com/twmb/franz-go/pkg/sasl/plain"
	"github.com/twmb/franz-go/pkg/sasl/scram"

	"github.com/bachhieu/go-micro-chassis/brokers"
	"github.com/bachhieu/go-micro-chassis/config"
)

// Section is the config section that holds one section per client, keyed
// by the client name: kafka.<name>.
const Section = "kafka"

// Values of Config.Start.
const (
	StartEarliest = "earliest"
	StartLatest   = "latest"
)

// Values of Config.SASL.
const (
	SASLPlain       = "plain"
	SASLScramSHA256 = "scram-sha-256"
	SASLScramSHA512 = "scram-sha-512"
)

// Config is the section of a client.
type Config struct {
	// Brokers are the host:port addresses to find the cluster with.
	Brokers []string `koanf:"brokers"`
	// TLS connects with TLS and verifies the certificates of the brokers.
	TLS bool `koanf:"tls"`
	// SASL is the authentication mechanism: plain, scram-sha-256 or
	// scram-sha-512. Empty means no authentication.
	SASL string `koanf:"sasl"`
	// Username and Password are the SASL credentials; give the password as
	// a reference such as ${env:KAFKA_PASSWORD}.
	Username string        `koanf:"username"`
	Password config.Secret `koanf:"password"`
	// ConnectTimeout bounds the first connection and the check of the
	// topics, in Init.
	ConnectTimeout time.Duration `koanf:"connect_timeout"`
	// PublishTimeout bounds one Publish, whatever its context allows.
	PublishTimeout time.Duration `koanf:"publish_timeout"`
	// Group is the consumer group; the replicas of a service share one, so
	// that each message goes to one of them. Required with a subscription.
	Group string `koanf:"group"`
	// Start is where a group without committed offsets starts reading:
	// earliest for the whole topic, latest for the messages added after it
	// joined.
	Start string `koanf:"start"`
	// Declare creates the topics of the subscriptions and the dead letter
	// topic when they are missing. Without it, a missing topic fails Init.
	Declare bool `koanf:"declare"`
	// Partitions and Replicas are those of the topics Declare creates; -1
	// means the default of the cluster.
	Partitions int32 `koanf:"partitions"`
	Replicas   int16 `koanf:"replicas"`

	brokers.ConsumerConfig `koanf:",squash"`
}

// DefaultConfig returns the values a client gets for the keys its section
// does not set: 10s connect and publish timeouts, a start at the earliest
// message, the cluster's defaults for new topics and
// brokers.DefaultConsumerConfig.
func DefaultConfig() Config {
	return Config{
		ConnectTimeout: 10 * time.Second,
		PublishTimeout: 10 * time.Second,
		Start:          StartEarliest,
		Partitions:     -1,
		Replicas:       -1,
		ConsumerConfig: brokers.DefaultConsumerConfig(),
	}
}

// Validate reports a missing or invalid address or a value out of range.
func (c Config) Validate() error {
	var errs []error
	if len(c.Brokers) == 0 {
		errs = append(errs, errors.New("brokers is required"))
	}
	for _, b := range c.Brokers {
		if host, port, err := net.SplitHostPort(b); err != nil || host == "" || port == "" {
			errs = append(errs, fmt.Errorf("broker %q must be host:port", b))
		}
	}
	if !slices.Contains([]string{"", SASLPlain, SASLScramSHA256, SASLScramSHA512}, c.SASL) {
		errs = append(errs, fmt.Errorf("sasl %q must be plain, scram-sha-256 or scram-sha-512", c.SASL))
	}
	if c.SASL != "" && (c.Username == "" || c.Password == "") {
		errs = append(errs, errors.New("sasl needs username and password"))
	}
	if c.SASL == "" && c.Username != "" {
		errs = append(errs, errors.New("username needs sasl"))
	}
	if c.ConnectTimeout <= 0 || c.PublishTimeout <= 0 {
		errs = append(errs, errors.New("connect_timeout and publish_timeout must be > 0"))
	}
	if c.Start != StartEarliest && c.Start != StartLatest {
		errs = append(errs, fmt.Errorf("start %q must be earliest or latest", c.Start))
	}
	if c.Partitions < 1 && c.Partitions != -1 || c.Replicas < 1 && c.Replicas != -1 {
		errs = append(errs, errors.New("partitions and replicas must be >= 1, or -1"))
	}
	if err := c.ConsumerConfig.Validate(); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// connOptions are the options that every connection needs.
func (c Config) connOptions() []kgo.Opt {
	opts := []kgo.Opt{kgo.SeedBrokers(c.Brokers...)}
	if c.TLS {
		opts = append(opts, kgo.DialTLS())
	}
	var mechanism sasl.Mechanism
	switch c.SASL {
	case SASLPlain:
		mechanism = plain.Auth{User: c.Username, Pass: c.Password.Reveal()}.AsMechanism()
	case SASLScramSHA256:
		mechanism = scram.Auth{User: c.Username, Pass: c.Password.Reveal()}.AsSha256Mechanism()
	case SASLScramSHA512:
		mechanism = scram.Auth{User: c.Username, Pass: c.Password.Reveal()}.AsSha512Mechanism()
	default:
		return opts
	}
	return append(opts, kgo.SASL(mechanism))
}
