package oidc

import (
	"errors"
	"net/url"
	"time"
)

// section is the config section of the module.
const section = "auth.oidc"

// Config is the config section auth.oidc.
type Config struct {
	// Issuer is the URL of the provider, exactly as in the claim iss of its
	// tokens. For Keycloak: https://<host>/realms/<realm>. Required.
	Issuer string `koanf:"issuer"`
	// Audience is this service in the claim aud, usually its client ID. Required:
	// without it, a token made for another service would work here. In Keycloak, a
	// token has it when the client that asked for the token has an audience mapper,
	// or when the user has a role of this client.
	Audience string `koanf:"audience"`
	// Timeout bounds one request to the provider.
	Timeout time.Duration `koanf:"timeout"`
}

// DefaultConfig returns the values used for the keys the config does not set: a
// timeout of 10s.
func DefaultConfig() Config { return Config{Timeout: 10 * time.Second} }

// Validate reports a config that cannot work.
func (c Config) Validate() error {
	var errs []error
	if u, err := url.Parse(c.Issuer); err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" {
		errs = append(errs, errors.New("issuer must be a URL such as https://sso.example.com/realms/shop"))
	}
	if c.Audience == "" {
		errs = append(errs, errors.New("audience is required"))
	}
	if c.Timeout <= 0 {
		errs = append(errs, errors.New("timeout must be > 0"))
	}
	return errors.Join(errs...)
}
