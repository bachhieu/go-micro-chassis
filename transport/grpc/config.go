package grpcserver

import (
	"time"

	"github.com/bachhieu/go-micro-chassis/contract"
)

// DefaultAddr is the listen address when neither the config section nor an
// option sets one.
const DefaultAddr = ":50051"

// Config is the config section of a server.
type Config struct {
	// Addr is the listen address, such as ":50051".
	Addr string `koanf:"addr"`
	// Reflection registers the reflection service (grpcurl, ...). Enable it
	// only where clients may list the API, such as dev.
	Reflection bool `koanf:"reflection"`
	// AccessLog logs one line per call. It is on by default.
	AccessLog bool `koanf:"access_log"`
	// SlowThreshold logs a unary call that took this long or longer at warn level,
	// also when AccessLog is false. The default is 1s; 0 turns it off.
	// A stream is never slow: it lives as long as its client wants.
	SlowThreshold time.Duration `koanf:"slow_threshold"`
}

// DefaultConfig returns the settings used when the config sets nothing.
func DefaultConfig() Config {
	return Config{AccessLog: true, SlowThreshold: contract.DefaultSlowThreshold}
}
