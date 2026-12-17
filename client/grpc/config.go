package grpcclient

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/bachhieu/go-micro-chassis/contract"
	"github.com/bachhieu/go-micro-chassis/resilience/circuitbreaker"
)

// section holds one client per key: clients.grpc.<name>.
const section = "clients.grpc"

// maxAttempts is the most that gRPC accepts.
const maxAttempts = 5

// ClientConfig is the config of one client.
type ClientConfig struct {
	// Target is the address, such as orders:50051. It is required. With several
	// replicas on Kubernetes, use a headless Service: the calls are spread over the
	// addresses that its DNS name returns.
	Target string `koanf:"target"`
	// Insecure connects without TLS, for a network that is trusted. By default the
	// server needs a certificate that the system trusts.
	Insecure bool `koanf:"insecure"`
	// Timeout bounds a unary call, its retries included. A stream has no timeout:
	// it lives as long as its context.
	Timeout time.Duration `koanf:"timeout"`
	// KeepaliveTime is how long a connection with calls may be silent before it is
	// checked, so that the loss of a server is noticed. A gRPC server closes
	// connections that are checked more often than it allows, every 5m by default.
	KeepaliveTime time.Duration `koanf:"keepalive_time"`
	// AccessLog logs every call. It is off by default.
	AccessLog bool `koanf:"access_log"`
	// SlowThreshold logs a unary call that took this long or longer at warn level,
	// also when AccessLog is false; 0 turns it off.
	SlowThreshold time.Duration `koanf:"slow_threshold"`
	// Retry sends a call again that got Unavailable.
	Retry RetryConfig `koanf:"retry"`
	// Breaker stops calling a server that keeps failing: Unavailable,
	// DeadlineExceeded, Internal, Unknown or DataLoss. It covers unary calls and is
	// off by default: failure_threshold is 0.
	Breaker circuitbreaker.Config `koanf:"breaker"`
}

// RetryConfig says which calls are sent again, and when.
type RetryConfig struct {
	// Methods are the methods that are safe to repeat, such as "/shop.Orders/Get",
	// or "/shop.Orders/" for all of a service. There are none by default.
	Methods []string `koanf:"methods"`
	// MaxAttempts counts every try, the first one included: 2 to 5.
	MaxAttempts int `koanf:"max_attempts"`
	// InitialInterval is the longest wait before the second try.
	InitialInterval time.Duration `koanf:"initial_interval"`
	// MaxInterval caps one wait.
	MaxInterval time.Duration `koanf:"max_interval"`
	// Multiplier grows the wait after each try.
	Multiplier float64 `koanf:"multiplier"`
}

// DefaultClientConfig returns the settings used when the config sets nothing.
func DefaultClientConfig() ClientConfig {
	breaker := circuitbreaker.DefaultConfig()
	breaker.FailureThreshold = 0
	return ClientConfig{
		Timeout:       10 * time.Second,
		KeepaliveTime: 6 * time.Minute,
		SlowThreshold: contract.DefaultSlowThreshold,
		Retry: RetryConfig{
			MaxAttempts:     3,
			InitialInterval: 100 * time.Millisecond,
			MaxInterval:     5 * time.Second,
			Multiplier:      2,
		},
		Breaker: breaker,
	}
}

// Validate reports a config that cannot work.
func (c ClientConfig) Validate() error {
	var errs []error
	if c.Target == "" {
		errs = append(errs, errors.New("target is required"))
	}
	if c.Timeout <= 0 {
		errs = append(errs, errors.New("timeout must be > 0"))
	}
	if c.KeepaliveTime < 10*time.Second { // gRPC raises it to 10s without a word
		errs = append(errs, errors.New("keepalive_time must be >= 10s"))
	}
	if c.SlowThreshold < 0 {
		errs = append(errs, errors.New("slow_threshold must be >= 0"))
	}
	if err := c.Retry.validate(); err != nil {
		errs = append(errs, err)
	}
	if c.Breaker.FailureThreshold > 0 {
		if err := c.Breaker.Validate(); err != nil {
			errs = append(errs, fmt.Errorf("breaker: %w", err))
		}
	}
	return errors.Join(errs...)
}

func (c RetryConfig) validate() error {
	if len(c.Methods) == 0 {
		return nil
	}
	var errs []error
	for _, method := range c.Methods {
		if service, _, ok := strings.Cut(strings.TrimPrefix(method, "/"), "/"); !ok || service == "" || !strings.HasPrefix(method, "/") {
			errs = append(errs, fmt.Errorf("retry: method %q must look like /shop.Orders/Get or /shop.Orders/", method))
		}
	}
	if c.MaxAttempts < 2 || c.MaxAttempts > maxAttempts {
		errs = append(errs, fmt.Errorf("retry: max_attempts must be 2 to %d", maxAttempts))
	}
	if c.InitialInterval <= 0 || c.MaxInterval < c.InitialInterval {
		errs = append(errs, errors.New("retry: initial_interval must be > 0 and at most max_interval"))
	}
	if c.Multiplier < 1 {
		errs = append(errs, errors.New("retry: multiplier must be >= 1"))
	}
	return errors.Join(errs...)
}

// serviceConfig returns the settings in the form that gRPC reads: spread the calls
// over the servers, and retry.
//
// https://github.com/grpc/grpc/blob/master/doc/service_config.md
func (c ClientConfig) serviceConfig() (string, error) {
	type methodName struct {
		Service string `json:"service"`
		Method  string `json:"method,omitempty"`
	}
	type retryPolicy struct {
		MaxAttempts          int      `json:"maxAttempts"`
		InitialBackoff       string   `json:"initialBackoff"`
		MaxBackoff           string   `json:"maxBackoff"`
		BackoffMultiplier    float64  `json:"backoffMultiplier"`
		RetryableStatusCodes []string `json:"retryableStatusCodes"`
	}
	type methodConfig struct {
		Name        []methodName `json:"name"`
		RetryPolicy retryPolicy  `json:"retryPolicy"`
	}
	var sc struct {
		LoadBalancing []map[string]any `json:"loadBalancingConfig"`
		Methods       []methodConfig   `json:"methodConfig,omitempty"`
	}
	sc.LoadBalancing = []map[string]any{{"round_robin": map[string]any{}}}
	if len(c.Retry.Methods) > 0 {
		m := methodConfig{RetryPolicy: retryPolicy{
			MaxAttempts:          c.Retry.MaxAttempts,
			InitialBackoff:       seconds(c.Retry.InitialInterval),
			MaxBackoff:           seconds(c.Retry.MaxInterval),
			BackoffMultiplier:    c.Retry.Multiplier,
			RetryableStatusCodes: []string{"UNAVAILABLE"},
		}}
		for _, method := range c.Retry.Methods {
			service, name, _ := strings.Cut(strings.TrimPrefix(method, "/"), "/")
			m.Name = append(m.Name, methodName{Service: service, Method: name})
		}
		sc.Methods = []methodConfig{m}
	}
	b, err := json.Marshal(sc)
	if err != nil {
		return "", fmt.Errorf("service config: %w", err)
	}
	return string(b), nil
}

// seconds returns d as protobuf writes a duration in JSON: "0.1s".
func seconds(d time.Duration) string {
	return strconv.FormatFloat(d.Seconds(), 'f', -1, 64) + "s"
}
