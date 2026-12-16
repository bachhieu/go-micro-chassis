package grpcserver

// DefaultAddr is the listen address when neither the config section nor an
// option sets one.
const DefaultAddr = ":9090"

// Config is the config section of a server.
type Config struct {
	// Addr is the listen address, such as ":9090".
	Addr string `koanf:"addr"`
	// Reflection registers the reflection service (grpcurl, ...). Enable it
	// only where clients may list the API, such as dev.
	Reflection bool `koanf:"reflection"`
}
