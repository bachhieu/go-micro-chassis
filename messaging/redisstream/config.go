package redisstream

import (
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/bachhieu/go-micro-chassis/messaging"
)

// Section is the config section that holds one section per consumer,
// keyed by the consumer name: consumers.<name>.
const Section = "consumers"

// Config is the section of a consumer.
type Config struct {
	// Client is the name of the redb client to read the stream with.
	Client string `koanf:"client"`
	// Stream is the stream to consume.
	Stream string `koanf:"stream"`
	// Group is the consumer group; the replicas of a service share one, so
	// that each entry goes to one of them.
	Group string `koanf:"group"`
	// Consumer is this replica's name in the group; it defaults to the
	// host name, which is unique per pod.
	Consumer string `koanf:"consumer"`
	// StartID is where a new group starts reading: "$" for the entries
	// added after it is created, "0" for the whole stream.
	StartID string `koanf:"start_id"`
	// Batch is the number of entries read, and claimed, at once.
	Batch int64 `koanf:"batch"`
	// Block is how long one read waits for new entries. Stop waits for the
	// read in progress, so it is also the longest a stop waits for it.
	Block time.Duration `koanf:"block"`
	// ClaimIdle is how long an entry stays pending, delivered but not
	// acknowledged, before this consumer claims it from a replica that
	// crashed or stopped. It must be longer than a handler can take with
	// its retries. 0 disables claiming.
	ClaimIdle time.Duration `koanf:"claim_idle"`
	// MaxDeliveries dead-letters a claimed entry, without running the
	// handler, once it was delivered this many times: a message that
	// keeps crashing its consumer must not crash them all.
	MaxDeliveries int64 `koanf:"max_deliveries"`

	messaging.ConsumerConfig `koanf:",squash"`
}

// DefaultConfig returns the values a consumer gets for the keys its
// section does not set: start at "$", batches of 10, 2s reads, claim after
// 1 minute, dead-letter after 5 deliveries, and
// messaging.DefaultConsumerConfig.
func DefaultConfig() Config {
	return Config{
		StartID:        "$",
		Batch:          10,
		Block:          2 * time.Second,
		ClaimIdle:      time.Minute,
		MaxDeliveries:  5,
		ConsumerConfig: messaging.DefaultConsumerConfig(),
	}
}

// Validate reports a missing name or a value out of range.
func (c Config) Validate() error {
	var errs []error
	if c.Client == "" || c.Stream == "" || c.Group == "" {
		errs = append(errs, errors.New("client, stream and group are required"))
	}
	if c.StartID == "" {
		errs = append(errs, errors.New("start_id is required"))
	}
	if c.Batch < 1 || c.MaxDeliveries < 1 {
		errs = append(errs, errors.New("batch and max_deliveries must be >= 1"))
	}
	if c.Block < time.Millisecond {
		errs = append(errs, errors.New("block must be >= 1ms"))
	}
	if c.ClaimIdle < 0 {
		errs = append(errs, errors.New("claim_idle must be >= 0"))
	}
	if c.ClaimIdle > 0 && c.HandlerTimeout > 0 && c.ClaimIdle <= c.HandlerTimeout {
		errs = append(errs, errors.New("claim_idle must be longer than handler_timeout"))
	}
	if c.DeadLetter != "" && c.DeadLetter == c.Stream {
		errs = append(errs, errors.New("dead_letter must differ from stream"))
	}
	if err := c.ConsumerConfig.Validate(); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// withConsumer fills in the consumer name.
func (c Config) withConsumer() Config {
	if c.Consumer == "" {
		host, err := os.Hostname()
		if err != nil || host == "" {
			host = "consumer-" + messaging.NewID()[:8]
		}
		c.Consumer = fmt.Sprintf("%s-%d", host, os.Getpid())
	}
	return c
}
