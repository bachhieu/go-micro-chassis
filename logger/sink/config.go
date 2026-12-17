package sink

import (
	"errors"
	"time"
)

// Config is the part of the config section every adapter shares. An adapter
// embeds it with `koanf:",squash"`.
type Config struct {
	// QueueSize is how many records wait to be sent. A record logged while the
	// queue is full is dropped: logging never blocks the service.
	QueueSize int `koanf:"queue_size"`
	// BatchSize is the most records sent at once.
	BatchSize int `koanf:"batch_size"`
	// FlushInterval is how long a record waits for others to fill its batch.
	FlushInterval time.Duration `koanf:"flush_interval"`
}

// DefaultConfig returns the settings used when the config sets nothing.
func DefaultConfig() Config {
	return Config{QueueSize: 10_000, BatchSize: 500, FlushInterval: time.Second}
}

// Validate reports a size or an interval that is not positive.
func (c Config) Validate() error {
	var errs []error
	if c.QueueSize <= 0 || c.BatchSize <= 0 {
		errs = append(errs, errors.New("queue_size and batch_size must be > 0"))
	}
	if c.FlushInterval <= 0 {
		errs = append(errs, errors.New("flush_interval must be > 0"))
	}
	return errors.Join(errs...)
}
