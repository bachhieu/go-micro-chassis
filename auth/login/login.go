// Package login lets people log in with Keycloak, Google, Facebook, GitHub or
// another OpenID Connect provider. It is a module with named clients, from the
// section auth.login.<name>:
//
//	_ = a.Register(login.Module())
//
// A login takes two routes. The first sends the browser to the provider, which
// sends it back to the second, the redirect_url of the config:
//
//	google, err := login.GetClient("google") // after the app has started
//
//	// GET /login/google
//	return google.Redirect(w, r)
//
//	// GET /login/google/callback
//	user, err := google.Callback(w, r)
//	if err != nil {
//		return err
//	}
//	// find or create the account of user.Issuer and user.ID, then start a session
//
// What follows is up to the service: this package tells who the user is, and
// keeps neither a session nor the token of the provider.
//
// Redirect and Callback are for net/http. Another transport, such as Fiber, uses
// Start and Finish, and sets their cookies itself.
package login

import (
	"context"
	"fmt"
	"net/http"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"golang.org/x/oauth2"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/internal/clients"
)

// Errors of GetClient. Match them with errors.Is.
var (
	// ErrClientNotFound means no client of that name is configured.
	ErrClientNotFound = clients.ErrNotFound
	// ErrClientNotReady means the module has not finished Init, or has stopped.
	ErrClientNotReady = clients.ErrNotReady
)

// manager holds the clients of the process (ADR 0003).
var manager = clients.New[*Client](section, "auth", opener{})

// Module returns the module to register, before the transports. Init asks each
// OpenID Connect provider for its settings, so it must be running.
func Module() app.Module { return manager }

// GetClient returns the client of that name, ErrClientNotReady or
// ErrClientNotFound.
func GetClient(name string) (*Client, error) { return manager.Client(name) }

// Client logs people in with one provider. It is safe for concurrent use.
type Client struct {
	name      string
	cfg       ClientConfig
	transport *http.Transport
	http      *http.Client
	provider  provider
	oauth     oauth2.Config
}

// New returns a client. name tells its cookie apart from those of other clients.
func New(ctx context.Context, name string, cfg ClientConfig) (*Client, error) {
	if !clientName.MatchString(name) {
		return nil, fmt.Errorf("the name of a client has only letters, digits, - and _, not %q", name)
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	c := &Client{
		name:      name,
		cfg:       cfg,
		transport: transport,
		http:      &http.Client{Transport: otelhttp.NewTransport(transport), Timeout: cfg.Timeout},
	}
	var err error
	if c.provider, err = newProvider(c.withHTTP(ctx), cfg); err != nil {
		c.Close()
		return nil, err
	}
	c.oauth = oauth2.Config{
		ClientID:     cfg.ClientID,
		ClientSecret: cfg.ClientSecret.Reveal(),
		RedirectURL:  cfg.RedirectURL,
		Endpoint:     c.provider.endpoint(),
		Scopes:       c.provider.scopes(),
	}
	if len(cfg.Scopes) > 0 {
		c.oauth.Scopes = cfg.Scopes
	}
	return c, nil
}

// Close closes the idle connections.
func (c *Client) Close() { c.transport.CloseIdleConnections() }

// withHTTP makes the OAuth libraries use the HTTP client of c.
func (c *Client) withHTTP(ctx context.Context) context.Context {
	return context.WithValue(ctx, oauth2.HTTPClient, c.http)
}

// opener creates the clients of the module.
type opener struct{}

func (opener) Open(ctx context.Context, name, section string) (*Client, error) {
	cfg := DefaultClientConfig()
	if err := config.UnmarshalKey(section, &cfg); err != nil {
		return nil, err
	}
	return New(ctx, name, cfg)
}

// Check always succeeds: a provider that is down stops new logins, not the
// service.
func (opener) Check(context.Context, *Client) error { return nil }

func (opener) Close(c *Client) { c.Close() }
