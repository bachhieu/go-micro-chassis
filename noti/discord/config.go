package discord

import (
	"errors"
	"net/url"
	"time"

	"github.com/bachhieu/go-micro-chassis/config"
)

// ClientConfig is the config of one client, noti.discord.<name>.
type ClientConfig struct {
	// Token is the bot token of the Discord developer portal, without the
	// "Bot " prefix. Required.
	Token config.Secret `koanf:"token"`
	// ChannelID is the channel of the messages that set none. The bot needs the
	// permission to send messages there.
	ChannelID string `koanf:"channel_id"`
	// Timeout bounds sending one message.
	Timeout time.Duration `koanf:"timeout"`
	// APIURL is the address of the Discord API with its version, for a proxy.
	APIURL string `koanf:"api_url"`
}

// DefaultClientConfig returns the values a client gets for the keys its section
// does not set: version 10 of the API, and 10s.
func DefaultClientConfig() ClientConfig {
	return ClientConfig{Timeout: 10 * time.Second, APIURL: "https://discord.com/api/v10"}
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
