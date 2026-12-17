// Package cors decides which web pages of another origin may call an HTTP
// server. transport/http and transport/fiber apply it from their config
// section:
//
//	servers:
//	  http:
//	    cors:
//	      allow_origins: ["https://admin.example.com"]
package cors

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bachhieu/go-micro-chassis/config"
)

// Config is the key cors of a server section. CORS is off without
// AllowOrigins. It has json tags too, for transport/fiber: a fiber.Config
// section is read by them.
type Config struct {
	// AllowOrigins are the origins that may call the server, such as
	// "https://admin.example.com", or "*" for all of them.
	AllowOrigins []string `koanf:"allow_origins" json:"allow_origins"`
	// AllowMethods are the methods they may use.
	AllowMethods []string `koanf:"allow_methods" json:"allow_methods"`
	// AllowHeaders are the request headers they may send.
	AllowHeaders []string `koanf:"allow_headers" json:"allow_headers"`
	// ExposeHeaders are the response headers they may read.
	ExposeHeaders []string `koanf:"expose_headers" json:"expose_headers"`
	// AllowCredentials lets them send cookies. It cannot go with "*".
	AllowCredentials bool `koanf:"allow_credentials" json:"allow_credentials"`
	// MaxAge is how long a browser may remember the answer to a preflight.
	MaxAge time.Duration `koanf:"max_age" json:"max_age"`
}

// DefaultConfig returns the settings used when the config sets nothing: CORS
// is off.
func DefaultConfig() Config {
	return Config{
		AllowMethods:  []string{"GET", "POST", "PUT", "PATCH", "DELETE"},
		AllowHeaders:  []string{"Authorization", "Content-Type", "X-Request-ID"},
		ExposeHeaders: []string{"X-Request-ID"},
		MaxAge:        10 * time.Minute,
	}
}

// Policy is a checked Config. A nil Policy means CORS is off.
type Policy struct{ cfg Config }

// NewWithKey is New with the config section at key, such as
// "servers.fiber.cors". Without a config, CORS is off.
func NewWithKey(key string) (*Policy, error) {
	c := DefaultConfig()
	if err := config.UnmarshalKey(key, &c); err != nil && !errors.Is(err, config.ErrNotInitialized) {
		return nil, fmt.Errorf("cors: %w", err)
	}
	return New(c)
}

// New checks cfg. It returns nil without AllowOrigins.
func New(cfg Config) (*Policy, error) {
	if len(cfg.AllowOrigins) == 0 {
		return nil, nil //nolint:nilnil // a nil Policy means CORS is off
	}
	for _, origin := range cfg.AllowOrigins {
		if origin == "*" {
			if cfg.AllowCredentials {
				return nil, fmt.Errorf(`cors: allow_credentials needs the list of origins, not "*"`)
			}
			continue
		}
		u, err := url.Parse(origin)
		if err != nil || u.Host == "" || origin != u.Scheme+"://"+u.Host {
			return nil, fmt.Errorf("cors: origin %q must look like https://example.com", origin)
		}
	}
	return &Policy{cfg: cfg}, nil
}

// IsPreflight reports whether a browser asks for permission: the request must
// be answered with the Headers alone. requestMethod is the header
// Access-Control-Request-Method.
func IsPreflight(method, requestMethod string) bool {
	return method == http.MethodOptions && requestMethod != ""
}

// Headers returns the headers to add to the response to origin, the header
// Origin of the request. They allow nothing when origin is not in the list.
func (p *Policy) Headers(origin string, preflight bool) map[string]string {
	h := map[string]string{"Vary": "Origin"}
	all := slices.Contains(p.cfg.AllowOrigins, "*")
	if origin == "" || !all && !slices.Contains(p.cfg.AllowOrigins, origin) {
		return h
	}
	h["Access-Control-Allow-Origin"] = origin
	if all {
		h["Access-Control-Allow-Origin"] = "*"
	}
	if p.cfg.AllowCredentials {
		h["Access-Control-Allow-Credentials"] = "true"
	}
	if !preflight {
		h["Access-Control-Expose-Headers"] = strings.Join(p.cfg.ExposeHeaders, ", ")
		return h
	}
	h["Access-Control-Allow-Methods"] = strings.Join(p.cfg.AllowMethods, ", ")
	h["Access-Control-Allow-Headers"] = strings.Join(p.cfg.AllowHeaders, ", ")
	h["Access-Control-Max-Age"] = strconv.Itoa(int(p.cfg.MaxAge.Seconds()))
	return h
}
