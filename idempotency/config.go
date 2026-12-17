package idempotency

import (
	"errors"
	"time"
)

// section is the config section of a Guard.
const section = "idempotency"

// Config is the config section idempotency. Durations are strings such as
// "24h" in the file.
type Config struct {
	// Enabled puts the check into the HTTP and Fiber servers. It is off by
	// default.
	Enabled bool `koanf:"enabled"`
	// RedisClient is the name of the redb client that keeps the keys. Empty
	// keeps them in the memory of the process: only for a service with one
	// replica, and a restart loses them.
	RedisClient string `koanf:"redis_client"`
	// MemoryMaxBytes bounds the keys and responses kept in memory. Past it, new
	// keys are refused as when Redis is down.
	MemoryMaxBytes int `koanf:"memory_max_bytes"`
	// CallerHeaders are the request headers that tell who calls. A retry must
	// send the same ones, so that nobody gets the response of another caller:
	// the stored response is sent before the service authenticates the request.
	CallerHeaders []string `koanf:"caller_headers"`
	// Routes are the routes to check. The others are left alone.
	Routes Routes `koanf:"routes"`
	// TTL is how long a response is kept, so how late a client may retry,
	// for the routes that do not set their own.
	TTL time.Duration `koanf:"ttl"`
	// LockTTL is how long a key stays taken when the process dies while the
	// handler runs. It must be longer than the slowest handler: past it, a
	// retry runs the handler a second time.
	LockTTL time.Duration `koanf:"lock_ttl"`
	// KeyPrefix starts every key in the store. Services that share a store
	// need different ones.
	KeyPrefix string `koanf:"key_prefix"`
}

// Routes lists routes such as "POST /orders/{id}/pay" or, with a TTL of its
// own, "POST /orders 72h". They follow the patterns of http.ServeMux, for Fiber
// too: the method comes first, without one every method is checked. The most
// specific route wins. Upper and lower case are the same.
type Routes struct {
	// Required routes refuse a request without a key (400), and every request
	// while the store fails (503).
	Required []string `koanf:"required"`
	// Optional routes run the handler without the check when the request has
	// no key, or while the store fails, which is logged.
	Optional []string `koanf:"optional"`
}

// DefaultConfig returns the settings used when the config sets nothing: off,
// in memory up to 64 MiB, with a 24h TTL, a 1m lock TTL, and the callers told
// apart by Authorization and Cookie.
func DefaultConfig() Config {
	return Config{
		MemoryMaxBytes: 64 << 20,
		CallerHeaders:  []string{"Authorization", "Cookie"},
		TTL:            24 * time.Hour,
		LockTTL:        time.Minute,
		KeyPrefix:      "idempotency:",
	}
}

// Validate reports a config that cannot work. A config that is not enabled
// always can.
func (c Config) Validate() error {
	if !c.Enabled {
		return nil
	}
	var errs []error
	if len(c.Routes.Required)+len(c.Routes.Optional) == 0 {
		errs = append(errs, errors.New("routes must list at least one route"))
	}
	if c.RedisClient == "" && c.MemoryMaxBytes <= 0 {
		errs = append(errs, errors.New("memory_max_bytes must be > 0 without redis_client"))
	}
	if c.LockTTL < time.Millisecond {
		errs = append(errs, errors.New("lock_ttl must be >= 1ms"))
	}
	if c.TTL < c.LockTTL {
		errs = append(errs, errors.New("ttl must be >= lock_ttl"))
	}
	if c.KeyPrefix == "" {
		errs = append(errs, errors.New("key_prefix is required"))
	}
	return errors.Join(errs...)
}
