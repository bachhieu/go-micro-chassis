// Package service is parsed by the tests of "chassis config docs".
package service

import (
	"time"

	"example.com/limits"
)

// Section holds one section per service.
const Section = "services"

// Config is the section of a service.
type Config struct {
	// Mode is a|b,
	// on two lines.
	Mode     string                  `koanf:"mode" validate:"oneof=a b"`
	Timeout  time.Duration           `koanf:"timeout"` // how long a <name> waits
	Clients  map[string]ClientConfig `koanf:"clients"`
	Limits   *limits.Config          `koanf:"limits"`
	Hidden   string                  `koanf:"-"`
	Untagged string

	// Others are keyed by their name in the section itself.
	Others map[string]ClientConfig `koanf:",remain"`

	Shared `koanf:",squash"`
}

// ClientConfig is nested: it has no section.
type ClientConfig struct {
	Addrs []string `koanf:"addrs"`
}

// Shared is squashed into Config.
type Shared struct {
	Retries int `koanf:"retries"`
}

type service struct{ name string }

func (s service) load(config interface{ UnmarshalKey(string, any) error }) error {
	return config.UnmarshalKey(Section+"."+s.name, new(Config))
}
