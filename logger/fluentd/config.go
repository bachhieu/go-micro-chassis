package fluentd

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"time"

	"github.com/bachhieu/go-micro-chassis/logger/sink"
)

// Config is the config section of the module, log.sinks.fluentd.
type Config struct {
	// Addr is the host:port of the forward input.
	Addr string `koanf:"addr"`
	// Tag routes the records in Fluentd. Empty means the service name
	// (app.name), then "app".
	Tag string `koanf:"tag"`
	// TLS connects with TLS and verifies the certificate of the server.
	TLS bool `koanf:"tls"`
	// Timeout bounds the connection and each write.
	Timeout time.Duration `koanf:"timeout"`

	sink.Config `koanf:",squash"`
}

// DefaultConfig returns the settings used when the config sets nothing.
func DefaultConfig() Config {
	return Config{Addr: "127.0.0.1:24224", Timeout: 3 * time.Second, Config: sink.DefaultConfig()}
}

// Validate reports a malformed address or a timeout that is not positive.
func (c Config) Validate() error {
	var errs []error
	if _, _, err := c.hostPort(); err != nil {
		errs = append(errs, err)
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

func (c Config) hostPort() (host string, port int, err error) {
	host, p, err := net.SplitHostPort(c.Addr)
	if err != nil {
		return "", 0, fmt.Errorf("addr: %w", err)
	}
	port, err = strconv.Atoi(p)
	if err != nil || host == "" || port < 1 || port > 65535 {
		return "", 0, fmt.Errorf("addr %q must be host:port", c.Addr)
	}
	return host, port, nil
}
