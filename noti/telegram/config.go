package telegram

import (
	"errors"
	"net/url"
	"time"

	"github.com/bachhieu/go-micro-chassis/config"
)

// ClientConfig is the config of one client, noti.telegram.<name>.
type ClientConfig struct {
	// Token is the bot token given by @BotFather. Required.
	Token config.Secret `koanf:"token"`
	// ChatID is the chat of the messages that set none: an ID, or @name for a
	// public channel.
	ChatID string `koanf:"chat_id"`
	// Timeout bounds sending one message.
	Timeout time.Duration `koanf:"timeout"`
	// APIURL is the address of the Bot API, for a proxy or a self-hosted server.
	APIURL string `koanf:"api_url"`
}

// DefaultClientConfig returns the values a client gets for the keys its section
// does not set: the public Bot API, and 10s.
func DefaultClientConfig() ClientConfig {
	return ClientConfig{Timeout: 10 * time.Second, APIURL: "https://api.telegram.org"}
}

// Validate reports a config that cannot work.
func (c ClientConfig) Validate() error {
	var errs []error
	if c.Token == "" {
		errs = append(errs, errors.New("token is required"))
	}
	if c.Timeout <= 0 {
		errs = append(errs, errors.New("timeout must be > 0"))
	}
	if u, err := url.Parse(c.APIURL); err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		errs = append(errs, errors.New("api_url must be http://host or https://host"))
	}
	return errors.Join(errs...)
}
