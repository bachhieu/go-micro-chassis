package mail

import (
	"errors"
	"fmt"
	netmail "net/mail"
	"time"

	"github.com/bachhieu/go-micro-chassis/config"
)

// Values of ClientConfig.TLS.
const (
	// TLSImplicit starts with TLS, usually on port 465.
	TLSImplicit = "implicit"
	// TLSStartTLS upgrades a plain connection, usually on port 587. A server
	// that does not offer it is an error, never a plain session.
	TLSStartTLS = "starttls"
	// TLSNone sends in clear text: only for a server on the same machine.
	TLSNone = "none"
)

// ClientConfig is the config of one client, noti.mail.<name>.
type ClientConfig struct {
	// Host is the SMTP server, such as email-smtp.eu-west-1.amazonaws.com.
	// Required.
	Host string `koanf:"host"`
	Port int    `koanf:"port"`
	// TLS is TLSImplicit, TLSStartTLS or TLSNone.
	TLS string `koanf:"tls"`
	// Username and Password log in; without a username there is no login. The
	// server must offer AUTH PLAIN. With TLSNone they are only for this machine.
	Username string        `koanf:"username"`
	Password config.Secret `koanf:"password"`
	// From is the sender of the messages that set none, such as
	// "Orders <no-reply@example.com>".
	From string `koanf:"from"`
	// Timeout bounds sending one message.
	Timeout time.Duration `koanf:"timeout"`
}

// DefaultClientConfig returns the values a client gets for the keys its section
// does not set: port 465 with TLS, and 30s.
func DefaultClientConfig() ClientConfig {
	return ClientConfig{Port: 465, TLS: TLSImplicit, Timeout: 30 * time.Second}
}

// Validate reports a config that cannot work.
func (c ClientConfig) Validate() error {
	var errs []error
	if c.Host == "" {
		errs = append(errs, errors.New("host is required"))
	}
	if c.Port < 1 || c.Port > 65535 {
		errs = append(errs, errors.New("port must be from 1 to 65535"))
	}
	if c.TLS != TLSImplicit && c.TLS != TLSStartTLS && c.TLS != TLSNone {
		errs = append(errs, fmt.Errorf("tls must be %q, %q or %q", TLSImplicit, TLSStartTLS, TLSNone))
	}
	local := c.Host == "localhost" || c.Host == "127.0.0.1" || c.Host == "::1" // as net/smtp, which refuses the others
	if c.TLS == TLSNone && c.Username != "" && !local {
		errs = append(errs, fmt.Errorf("username needs tls %q or %q: the password would be sent in clear text", TLSImplicit, TLSStartTLS))
	}
	if c.From != "" {
		if _, err := netmail.ParseAddress(c.From); err != nil {
			errs = append(errs, fmt.Errorf("from: %w", err))
		}
	}
	if c.Timeout <= 0 {
		errs = append(errs, errors.New("timeout must be > 0"))
	}
	return errors.Join(errs...)
}
