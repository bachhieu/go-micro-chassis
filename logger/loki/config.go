package loki

import (
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger/sink"
)

// Config is the config section of the module, log.sinks.loki.
type Config struct {
	// URL is the address of Loki, such as http://loki:3100. Required.
	URL string `koanf:"url"`
	// Labels are added to those of every stream: service, env and level. Keep
	// to values that rarely change, never an ID: each set of values is a
	// stream of its own in Loki.
	Labels map[string]string `koanf:"labels"`
	// TenantID is the X-Scope-OrgID header of a multi-tenant Loki.
	TenantID string `koanf:"tenant_id"`
	// Username and Password turn on basic authentication.
	Username string        `koanf:"username"`
	Password config.Secret `koanf:"password"`
	// Timeout bounds one push.
	Timeout time.Duration `koanf:"timeout"`

	sink.Config `koanf:",squash"`
}

// DefaultConfig returns the settings used when the config sets nothing.
func DefaultConfig() Config {
	return Config{Timeout: 5 * time.Second, Config: sink.DefaultConfig()}
}

// Validate reports a missing or malformed URL or a timeout that is not
// positive.
func (c Config) Validate() error {
	var errs []error
	if u, err := url.Parse(c.URL); err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		errs = append(errs, errors.New("url must be http://host:port or https://host:port"))
	}
	if c.Timeout <= 0 {
		errs = append(errs, errors.New("timeout must be > 0"))
	}
	if err := c.Config.Validate(); err != nil {
		errs = append(errs, err)
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	return nil
}
