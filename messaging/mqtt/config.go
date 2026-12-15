package mqtt

import (
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"time"

	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/messaging"
)

// Section is the config section that holds one section per client, keyed
// by the client name: mqtt.<name>.
const Section = "mqtt"

// Config is the section of a client.
type Config struct {
	// URLs are the broker addresses, tried in turn: mqtt://host:1883,
	// tls://host:8883, ws://host:8083/mqtt or wss://...
	URLs []string `koanf:"urls"`
	// ClientID identifies the session on the broker; it must be unique per
	// replica and stable across restarts to resume a session. It defaults
	// to <host name>-<client name>.
	ClientID string `koanf:"client_id"`
	// Username and Password authenticate the client; give the password as
	// a reference such as ${env:MQTT_PASSWORD}.
	Username string        `koanf:"username"`
	Password config.Secret `koanf:"password"`
	// KeepAlive is the ping interval the broker uses to detect a dead
	// client.
	KeepAlive time.Duration `koanf:"keep_alive"`
	// ConnectTimeout bounds the first connection, in Init.
	ConnectTimeout time.Duration `koanf:"connect_timeout"`
	// SessionExpiry keeps the session, its subscriptions and the QoS 1
	// messages not acknowledged yet, on the broker for this long after a
	// disconnect, so that a restarted replica gets them. 0 ends the session
	// with the connection: unacknowledged messages are then lost, except
	// on a shared subscription, where the broker sends them to another
	// member.
	SessionExpiry time.Duration `koanf:"session_expiry"`
	// QoS is the quality of service of the subscriptions and of Publish:
	// 0 at most once, 1 at least once.
	QoS byte `koanf:"qos"`
	// SharedGroup, when set, subscribes as $share/<group>/<filter>: the
	// replicas that share it split the messages instead of each getting
	// all of them.
	SharedGroup string `koanf:"shared_group"`

	messaging.ConsumerConfig `koanf:",squash"`
}

// DefaultConfig returns the values a client gets for the keys its section
// does not set: 30s keep-alive, 10s connect timeout, no session expiry,
// QoS 1 and messaging.DefaultConsumerConfig.
func DefaultConfig() Config {
	return Config{
		KeepAlive:      30 * time.Second,
		ConnectTimeout: 10 * time.Second,
		QoS:            1,
		ConsumerConfig: messaging.DefaultConsumerConfig(),
	}
}

// Validate reports a missing or invalid URL or a value out of range.
func (c Config) Validate() error {
	var errs []error
	if len(c.URLs) == 0 {
		errs = append(errs, errors.New("urls is required"))
	}
	for _, u := range c.URLs {
		if _, err := parseURL(u); err != nil {
			errs = append(errs, err)
		}
	}
	if c.KeepAlive < time.Second || c.KeepAlive > math.MaxUint16*time.Second {
		errs = append(errs, errors.New("keep_alive must be between 1s and 65535s"))
	}
	if c.ConnectTimeout <= 0 {
		errs = append(errs, errors.New("connect_timeout must be > 0"))
	}
	if c.SessionExpiry < 0 || c.SessionExpiry > math.MaxUint32*time.Second {
		errs = append(errs, errors.New("session_expiry must be between 0 and 4294967295s"))
	}
	if c.QoS > 1 {
		errs = append(errs, errors.New("qos must be 0 or 1"))
	}
	if c.Concurrency > math.MaxUint16 {
		errs = append(errs, errors.New("concurrency must be <= 65535"))
	}
	if err := c.ConsumerConfig.Validate(); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func parseURL(s string) (*url.URL, error) {
	u, err := url.Parse(s)
	if err != nil {
		return nil, fmt.Errorf("url %q: %w", s, err)
	}
	switch u.Scheme {
	case "mqtt", "tcp", "tls", "ssl", "mqtts", "ws", "wss":
	default:
		return nil, fmt.Errorf("url %q: scheme must be mqtt, tls, ws or wss", s)
	}
	if u.Host == "" {
		return nil, fmt.Errorf("url %q: no host", s)
	}
	return u, nil
}

// withClientID fills in the client ID.
func (c Config) withClientID(name string) Config {
	if c.ClientID == "" {
		host, err := os.Hostname()
		if err != nil || host == "" {
			host = messaging.NewID()[:8]
		}
		c.ClientID = host + "-" + name
	}
	return c
}
