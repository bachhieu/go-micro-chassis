package httpserver

import (
	"time"

	"github.com/bachhieu/go-micro-chassis/contract"
	"github.com/bachhieu/go-micro-chassis/transport/cors"
)

// DefaultAddr is the listen address when neither the config section, an
// option nor the app config (app.addr) sets one.
const DefaultAddr = ":5000"

// Config is the config section of a server. Durations are strings such as
// "5s" in the file.
type Config struct {
	// Addr is the listen address, such as ":5000". Empty means app.addr,
	// then DefaultAddr.
	Addr string `koanf:"addr"`
	// ReadHeaderTimeout bounds reading the request headers.
	ReadHeaderTimeout time.Duration `koanf:"read_header_timeout"`
	// ReadTimeout bounds reading the whole request, body included.
	ReadTimeout time.Duration `koanf:"read_timeout"`
	// WriteTimeout bounds writing the response.
	WriteTimeout time.Duration `koanf:"write_timeout"`
	// IdleTimeout bounds how long a keep-alive connection waits for the
	// next request.
	IdleTimeout time.Duration `koanf:"idle_timeout"`
	// AccessLog logs one line per request. It is on by default.
	AccessLog bool `koanf:"access_log"`
	// SlowThreshold logs a request that took this long or longer at warn level,
	// also when AccessLog is false. The default is 1s; 0 turns it off.
	SlowThreshold time.Duration `koanf:"slow_threshold"`
	// CORS lets web pages of other origins call the server. It is off
	// without origins.
	CORS cors.Config `koanf:"cors"`
}

// DefaultConfig returns the settings used when the config sets nothing.
func DefaultConfig() Config {
	return Config{
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
		AccessLog:         true,
		SlowThreshold:     contract.DefaultSlowThreshold,
		CORS:              cors.DefaultConfig(),
	}
}
