// Package oidc checks the tokens that Keycloak, or another OpenID Connect
// provider, gives to the callers of a service. The Verifier is a module, and the
// auth.Authenticator of the transports:
//
//	verifier := oidc.New() // reads section "auth.oidc"
//	_ = a.Register(verifier)
//
//	mux.Handle("GET /orders/{id}", httpserver.Authenticate(httpserver.HandlerFunc(getOrder), verifier))
//
// It only needs the public keys of the provider: no request is sent to it for a
// token, so a token that was revoked works until it expires. Let access tokens
// live for minutes.
package oidc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/auth"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/contract"
	"github.com/bachhieu/go-micro-chassis/logger"
)

const (
	// leeway is how far the clocks of the provider and the service may be apart.
	leeway = 30 * time.Second
	// maxBody bounds what is read from the provider.
	maxBody = 1 << 20
)

// algorithms are those with a public key. With HS256, whoever can check a token
// could also make one.
var algorithms = []jose.SignatureAlgorithm{
	jose.RS256, jose.RS384, jose.RS512, jose.PS256, jose.PS384, jose.PS512,
	jose.ES256, jose.ES384, jose.ES512, jose.EdDSA,
}

// Verifier checks tokens. It is safe for concurrent use.
type Verifier struct {
	cfg       Config
	transport *http.Transport
	client    *http.Client
	keys      atomic.Pointer[keySet] // nil before Init
}

var (
	_ app.Module         = (*Verifier)(nil)
	_ auth.Authenticator = (*Verifier)(nil)
)

// New returns the verifier of the config section auth.oidc. Register it before
// the transports.
func New() *Verifier {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	return &Verifier{transport: transport, client: &http.Client{Transport: otelhttp.NewTransport(transport)}}
}

// Name returns "auth.oidc", the config section.
func (*Verifier) Name() string { return section }

// Category returns "auth".
func (*Verifier) Category() string { return "auth" }

// Validate does nothing: Init reads and validates the config.
func (*Verifier) Validate(context.Context) error { return nil }

// Init reads the config, then the keys of the provider, which must be running.
func (v *Verifier) Init(ctx context.Context) error {
	cfg := DefaultConfig()
	if err := config.UnmarshalKey(section, &cfg); err != nil {
		return fmt.Errorf("%s: %w", section, err)
	}
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("%s: %w", section, err)
	}
	v.cfg = cfg
	v.client.Timeout = cfg.Timeout

	var provider struct {
		Issuer  string `json:"issuer"`
		JWKSURI string `json:"jwks_uri"`
	}
	if err := getJSON(ctx, v.client, strings.TrimSuffix(cfg.Issuer, "/")+"/.well-known/openid-configuration", &provider); err != nil {
		return fmt.Errorf("%s: discover %s: %w", section, cfg.Issuer, err)
	}
	if provider.Issuer != cfg.Issuer {
		return fmt.Errorf("%s: issuer is %q in the config, but the provider calls itself %q", section, cfg.Issuer, provider.Issuer)
	}
	keys := &keySet{url: provider.JWKSURI, client: v.client}
	if err := keys.fetch(ctx); err != nil {
		return fmt.Errorf("%s: %w", section, err)
	}
	v.keys.Store(keys)
	logger.Info(ctx, "token verifier ready", "module", section, "issuer", cfg.Issuer, "audience", cfg.Audience)
	return nil
}

// Start returns at once: the verifier is ready after Init.
func (*Verifier) Start(context.Context, func()) error { return nil }

// Check always succeeds: the keys are in memory, so tokens can be checked while
// the provider is down.
func (*Verifier) Check(context.Context) error { return nil }

// Stop closes the connections to the provider.
func (v *Verifier) Stop(context.Context) error {
	v.keys.Store(nil)
	v.transport.CloseIdleConnections()
	return nil
}

// Authenticate implements auth.Authenticator. The error is a
// contract.ErrUnauthorized when the token is not valid, and a
// contract.ErrUnavailable when the keys to check it cannot be read.
func (v *Verifier) Authenticate(ctx context.Context, token string) (*auth.User, error) {
	keys := v.keys.Load()
	if keys == nil {
		return nil, contract.ErrUnavailable.Wrap(fmt.Errorf("%s: not ready", section))
	}
	parsed, err := jwt.ParseSigned(token, algorithms)
	if err != nil {
		return nil, unauthorized(err)
	}
	key, err := keys.key(ctx, parsed.Headers[0].KeyID)
	if errors.Is(err, errUnknownKey) {
		return nil, unauthorized(err)
	}
	if err != nil {
		return nil, contract.ErrUnavailable.Wrap(fmt.Errorf("%s: %w", section, err))
	}
	var standard jwt.Claims
	var claims map[string]any
	if err := parsed.Claims(key, &standard, &claims); err != nil {
		return nil, unauthorized(err)
	}
	if err := v.validate(standard, claims); err != nil {
		return nil, unauthorized(err)
	}
	return auth.UserFromClaims(claims, v.cfg.Audience), nil
}

func (v *Verifier) validate(standard jwt.Claims, claims map[string]any) error {
	if standard.Expiry == nil { // the library accepts a token that never expires
		return errors.New("token has no exp")
	}
	if standard.Subject == "" {
		return errors.New("token has no sub")
	}
	// Keycloak signs its ID, logout and other tokens with the same key.
	if typ, ok := claims["typ"].(string); ok && !strings.EqualFold(typ, "Bearer") {
		return fmt.Errorf("token is of type %q, not an access token", typ)
	}
	expected := jwt.Expected{Issuer: v.cfg.Issuer, AnyAudience: jwt.Audience{v.cfg.Audience}}
	if err := standard.ValidateWithLeeway(expected, leeway); err != nil {
		return fmt.Errorf("%w (iss %q, aud %q)", err, standard.Issuer, []string(standard.Audience))
	}
	return nil
}

func unauthorized(err error) error {
	return contract.ErrUnauthorized.Wrap(fmt.Errorf("%s: %w", section, err))
}

// getJSON reads the JSON at url into v.
func getJSON(ctx context.Context, client *http.Client, url string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("ask provider: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(v); err != nil {
		return fmt.Errorf("GET %s: %w", url, err)
	}
	return nil
}
