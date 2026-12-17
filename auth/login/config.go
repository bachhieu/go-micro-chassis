package login

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"time"

	"github.com/bachhieu/go-micro-chassis/config"
)

// section is the config section of the module.
const section = "auth.login"

// The values of ClientConfig.Provider.
const (
	ProviderKeycloak = "keycloak"
	ProviderGoogle   = "google"
	ProviderFacebook = "facebook"
	ProviderGitHub   = "github"
	// ProviderOIDC is any other provider that speaks OpenID Connect.
	ProviderOIDC = "oidc"
)

// clientName is what the name of a client may be: it is a part of a cookie name.
var clientName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// ClientConfig is the config of one client, auth.login.<name>.
type ClientConfig struct {
	// Provider is keycloak, google, facebook, github or oidc. Required.
	Provider string `koanf:"provider"`
	// Issuer is the URL of the provider, for keycloak and oidc only. For Keycloak:
	// https://<host>/realms/<realm>.
	Issuer string `koanf:"issuer"`
	// ClientID and ClientSecret are those that the provider gave to the service.
	// Required.
	ClientID     string        `koanf:"client_id"`
	ClientSecret config.Secret `koanf:"client_secret"`
	// RedirectURL is the URL of the callback route of the service, exactly as it is
	// registered at the provider. It must be https, except on this machine.
	// Required.
	RedirectURL string `koanf:"redirect_url"`
	// Scopes replace the default ones, which ask for the name and the email.
	Scopes []string `koanf:"scopes"`
	// Timeout bounds one request to the provider.
	Timeout time.Duration `koanf:"timeout"`
}

// DefaultClientConfig returns the values a client gets for the keys its section
// does not set: a timeout of 10s.
func DefaultClientConfig() ClientConfig { return ClientConfig{Timeout: 10 * time.Second} }

// Validate reports a config that cannot work.
func (c ClientConfig) Validate() error {
	var errs []error
	switch c.Provider {
	case ProviderKeycloak, ProviderOIDC:
		if u, err := url.Parse(c.Issuer); err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" {
			errs = append(errs, errors.New("issuer must be a URL such as https://sso.example.com/realms/shop"))
		}
	case ProviderGoogle, ProviderFacebook, ProviderGitHub:
		if c.Issuer != "" {
			errs = append(errs, fmt.Errorf("issuer is not for %s", c.Provider))
		}
	default:
		errs = append(errs, fmt.Errorf("provider %q must be keycloak, google, facebook, github or oidc", c.Provider))
	}
	if c.ClientID == "" || c.ClientSecret == "" {
		errs = append(errs, errors.New("client_id and client_secret are required"))
	}
	if u, err := url.Parse(c.RedirectURL); err != nil || u.Host == "" || u.Scheme != "https" && !isLocal(u) {
		errs = append(errs, errors.New("redirect_url must be an https URL, or http on localhost"))
	}
	if c.Timeout <= 0 {
		errs = append(errs, errors.New("timeout must be > 0"))
	}
	return errors.Join(errs...)
}

func isLocal(u *url.URL) bool {
	host := u.Hostname()
	return u.Scheme == "http" && (host == "localhost" || host == "127.0.0.1" || host == "::1")
}
