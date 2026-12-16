package fiberserver

import (
	"time"

	"github.com/bachhieu/go-micro-chassis/transport/cors"
)

// DefaultAddr is the listen address when neither the config section, an
// option nor the app config (app.addr) sets one.
const DefaultAddr = ":8080"

// Config is the config section of a server. Durations are strings such as
// "5s" in the file.
type Config struct {
	// Addr is the listen address, such as ":8080". Empty means app.addr,
	// then DefaultAddr.
	Addr string `koanf:"addr"`
	// ReadTimeout bounds reading the whole request.
	ReadTimeout time.Duration `koanf:"read_timeout"`
	// WriteTimeout bounds writing the response.
	WriteTimeout time.Duration `koanf:"write_timeout"`
	// IdleTimeout bounds how long a keep-alive connection waits for the
	// next request.
	IdleTimeout time.Duration `koanf:"idle_timeout"`
	// BodyLimit is the largest request body in bytes.
	BodyLimit int `koanf:"body_limit"`
	// CORS lets web pages of other origins call the server. It is off
	// without origins.
	CORS cors.Config `koanf:"cors"`
}

// DefaultConfig returns the settings used when the config sets nothing.
func DefaultConfig() Config {
	return Config{
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 30 * time.Second,
		IdleTimeout:  120 * time.Second,
		BodyLimit:    4 << 20,
		CORS:         cors.DefaultConfig(),
	}
}
