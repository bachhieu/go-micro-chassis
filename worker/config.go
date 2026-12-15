package worker

import "time"

// Section is the config section that holds one section per pool, keyed by
// the pool name: workers.emails, workers.reports, ...
const Section = "workers"

// Config is the section of a pool.
type Config struct {
	// Size is the number of workers.
	Size int `koanf:"size" validate:"gte=1"`
	// QueueSize is how many tasks wait for a free worker; Submit blocks
	// when the queue is full.
	QueueSize int `koanf:"queue_size" validate:"gte=0"`
	// TaskTimeout bounds each task; 0 means no timeout.
	TaskTimeout time.Duration `koanf:"task_timeout" validate:"gte=0"`
	// Drain runs the queued tasks on Stop, within the shutdown deadline.
	// When false, Stop drops them and waits only for the running ones.
	Drain bool `koanf:"drain"`
}

// DefaultConfig returns 4 workers, a queue of 100, no task timeout, drain
// on stop.
func DefaultConfig() Config {
	return Config{Size: 4, QueueSize: 100, Drain: true}
}
