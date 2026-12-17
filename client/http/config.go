package httpclient

import (
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/bachhieu/go-micro-chassis/contract"
	"github.com/bachhieu/go-micro-chassis/resilience/circuitbreaker"
	"github.com/bachhieu/go-micro-chassis/resilience/retry"
)

// section holds one client per key: clients.http.<name>.
const section = "clients.http"

// Format is what the other service answers with.
type Format string

// Formats.
const (
	// FormatContract is the response of package contract, as services built on
	// the chassis answer: the out of a call gets its data.
	FormatContract Format = "contract"
	// FormatJSON is any other JSON: the out of a call gets the whole body.
	FormatJSON Format = "json"
)

// ClientConfig is the config of one client.
type ClientConfig struct {
	// BaseURL starts the URL of every request, such as http://payment:8080. It is
	// required.
	BaseURL string `koanf:"base_url"`
	// Format is contract or json.
	Format Format `koanf:"format"`
	// Timeout bounds one try, until the last byte of the answer.
	Timeout time.Duration `koanf:"timeout"`
	// MaxIdleConnsPerHost is how many unused connections are kept for the next
	// requests.
	MaxIdleConnsPerHost int `koanf:"max_idle_conns_per_host"`
	// MaxResponseBytes bounds the answer that Get, Post, ... read.
	MaxResponseBytes int64 `koanf:"max_response_bytes"`
	// AccessLog logs every request. It is off by default.
	AccessLog bool `koanf:"access_log"`
	// SlowThreshold logs a request that took this long or longer at warn level,
	// also when AccessLog is false; 0 turns it off.
	SlowThreshold time.Duration `koanf:"slow_threshold"`
	// Retry sends a request again that got no answer, or 502, 503 or 504. It is
	// off by default: max_attempts is 1. Only requests that are safe to repeat are
	// sent again: GET, PUT, DELETE, and any with an Idempotency-Key.
	Retry retry.Policy `koanf:"retry"`
	// Breaker stops calling a service that keeps failing: no answer, or a 5xx. It
	// is off by default: failure_threshold is 0.
	Breaker circuitbreaker.Config `koanf:"breaker"`
}

// DefaultClientConfig returns the settings used when the config sets nothing.
func DefaultClientConfig() ClientConfig {
	policy := retry.DefaultPolicy()
	policy.MaxAttempts = 1
	breaker := circuitbreaker.DefaultConfig()
	breaker.FailureThreshold = 0
	return ClientConfig{
		Format:              FormatContract,
		Timeout:             10 * time.Second,
		MaxIdleConnsPerHost: 32,
		MaxResponseBytes:    10 << 20,
		SlowThreshold:       contract.DefaultSlowThreshold,
		Retry:               policy,
		Breaker:             breaker,
	}
}

// Validate reports a config that cannot work.
func (c ClientConfig) Validate() error {
	var errs []error
	u, err := url.Parse(c.BaseURL)
	switch {
	case c.BaseURL == "":
		errs = append(errs, errors.New("base_url is required"))
	case err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https"):
		errs = append(errs, errors.New("base_url must be a http or https URL"))
	case u.User != nil || u.RawQuery != "" || u.Fragment != "":
		errs = append(errs, errors.New("base_url must not have a user, a query or a fragment"))
	}
	if c.Format != FormatContract && c.Format != FormatJSON {
		errs = append(errs, fmt.Errorf("format must be %s or %s", FormatContract, FormatJSON))
	}
	if c.Timeout <= 0 {
		errs = append(errs, errors.New("timeout must be > 0"))
	}
	if c.MaxIdleConnsPerHost < 1 {
		errs = append(errs, errors.New("max_idle_conns_per_host must be >= 1"))
	}
	if c.MaxResponseBytes < 1 {
		errs = append(errs, errors.New("max_response_bytes must be >= 1"))
	}
	if c.SlowThreshold < 0 {
		errs = append(errs, errors.New("slow_threshold must be >= 0"))
	}
	if err := c.Retry.Validate(); err != nil {
		errs = append(errs, fmt.Errorf("retry: %w", err))
	}
	if c.Breaker.FailureThreshold > 0 {
		if err := c.Breaker.Validate(); err != nil {
			errs = append(errs, fmt.Errorf("breaker: %w", err))
		}
	}
	return errors.Join(errs...)
}
