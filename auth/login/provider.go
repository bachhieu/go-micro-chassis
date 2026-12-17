package login

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/bachhieu/go-micro-chassis/auth"
)

const (
	googleIssuer   = "https://accounts.google.com"
	facebookIssuer = "https://www.facebook.com"
	facebookDialog = "https://www.facebook.com/v26.0/dialog/oauth"
	facebookAPI    = "https://graph.facebook.com/v26.0"
	githubIssuer   = "https://github.com"
	githubAPI      = "https://api.github.com"
)

// maxBody bounds what is read from a provider.
const maxBody = 1 << 20

// provider is what differs between the providers.
type provider interface {
	endpoint() oauth2.Endpoint
	scopes() []string // the default ones
	authParams(a attempt) []oauth2.AuthCodeOption
	tokenParams(a attempt) []oauth2.AuthCodeOption
	user(ctx context.Context, token *oauth2.Token, a attempt) (*auth.User, error)
}

func newProvider(ctx context.Context, cfg ClientConfig) (provider, error) {
	switch cfg.Provider {
	case ProviderFacebook:
		return facebook{}, nil
	case ProviderGitHub:
		return github{}, nil
	case ProviderGoogle:
		return discover(ctx, googleIssuer, cfg)
	default:
		return discover(ctx, cfg.Issuer, cfg)
	}
}

// openID is a provider that speaks OpenID Connect: the ID token tells who the
// user is.
type openID struct {
	provider *oidc.Provider
	issuer   string
	clientID string
	idTokens *oidc.IDTokenVerifier
	// accessTokens is nil except for Keycloak, whose roles are only in there.
	accessTokens *oidc.IDTokenVerifier
}

func discover(ctx context.Context, issuer string, cfg ClientConfig) (provider, error) {
	p, err := oidc.NewProvider(ctx, issuer)
	if err != nil {
		return nil, fmt.Errorf("discover %s: %w", issuer, err)
	}
	o := &openID{
		provider: p, issuer: issuer, clientID: cfg.ClientID,
		idTokens: p.VerifierContext(ctx, &oidc.Config{ClientID: cfg.ClientID}),
	}
	if cfg.Provider == ProviderKeycloak {
		// Its audience is the services it is for, not this client. It comes from the
		// provider itself, so it was made for this login.
		o.accessTokens = p.VerifierContext(ctx, &oidc.Config{SkipClientIDCheck: true})
	}
	return o, nil
}

func (o *openID) endpoint() oauth2.Endpoint { return o.provider.Endpoint() }

func (*openID) scopes() []string { return []string{oidc.ScopeOpenID, "profile", "email"} }

func (*openID) authParams(a attempt) []oauth2.AuthCodeOption {
	return []oauth2.AuthCodeOption{oidc.Nonce(a.nonce), oauth2.S256ChallengeOption(a.verifier)}
}

func (*openID) tokenParams(a attempt) []oauth2.AuthCodeOption {
	return []oauth2.AuthCodeOption{oauth2.VerifierOption(a.verifier)}
}

func (o *openID) user(ctx context.Context, token *oauth2.Token, a attempt) (*auth.User, error) {
	raw, _ := token.Extra("id_token").(string)
	if raw == "" {
		return nil, errors.New("no ID token: the scopes must have openid")
	}
	id, err := o.idTokens.Verify(ctx, raw)
	if err != nil {
		return nil, fmt.Errorf("ID token: %w", err)
	}
	if subtle.ConstantTimeCompare([]byte(id.Nonce), []byte(a.nonce)) != 1 {
		return nil, errors.New("ID token: it was made for another login")
	}
	var claims map[string]any
	if err := id.Claims(&claims); err != nil {
		return nil, fmt.Errorf("ID token: %w", err)
	}
	user := auth.UserFromClaims(claims, o.clientID)
	user.Issuer = o.issuer // Google leaves out the https:// in some
	if o.accessTokens != nil {
		if user.Roles, err = o.roles(ctx, token.AccessToken); err != nil {
			return nil, err
		}
	}
	return user, nil
}

// roles returns the Keycloak roles in an access token.
func (o *openID) roles(ctx context.Context, raw string) ([]string, error) {
	token, err := o.accessTokens.Verify(ctx, raw)
	if err != nil {
		return nil, fmt.Errorf("access token: %w", err)
	}
	var claims map[string]any
	if err := token.Claims(&claims); err != nil {
		return nil, fmt.Errorf("access token: %w", err)
	}
	return auth.KeycloakRoles(claims, o.clientID), nil
}

// facebook has no ID token on the web: its API tells who the user is.
type facebook struct{}

func (facebook) endpoint() oauth2.Endpoint {
	return oauth2.Endpoint{
		AuthURL: facebookDialog, TokenURL: facebookAPI + "/oauth/access_token",
		AuthStyle: oauth2.AuthStyleInParams,
	}
}

func (facebook) scopes() []string { return []string{"public_profile", "email"} }

// authParams has no PKCE: Facebook does not document it for this flow.
func (facebook) authParams(attempt) []oauth2.AuthCodeOption { return nil }

func (facebook) tokenParams(attempt) []oauth2.AuthCodeOption { return nil }

func (facebook) user(ctx context.Context, token *oauth2.Token, _ attempt) (*auth.User, error) {
	body, err := get(ctx, token, facebookAPI+"/me?fields=id,name,email,picture.type(large)")
	if err != nil {
		return nil, err
	}
	var me struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Email   string `json:"email"`
		Picture struct {
			Data struct {
				URL string `json:"url"`
			} `json:"data"`
		} `json:"picture"`
	}
	claims, err := decode(body, &me)
	if err != nil {
		return nil, err
	}
	// Facebook does not tell whether the email is verified.
	return &auth.User{
		Issuer: facebookIssuer, ID: me.ID, Name: me.Name, Email: me.Email,
		Picture: me.Picture.Data.URL, Claims: claims,
	}, nil
}

// github has no ID token either.
type github struct{}

func (github) endpoint() oauth2.Endpoint {
	return oauth2.Endpoint{
		AuthURL: githubIssuer + "/login/oauth/authorize", TokenURL: githubIssuer + "/login/oauth/access_token",
		AuthStyle: oauth2.AuthStyleInParams,
	}
}

func (github) scopes() []string { return []string{"read:user", "user:email"} }

func (github) authParams(a attempt) []oauth2.AuthCodeOption {
	return []oauth2.AuthCodeOption{oauth2.S256ChallengeOption(a.verifier)}
}

func (github) tokenParams(a attempt) []oauth2.AuthCodeOption {
	return []oauth2.AuthCodeOption{oauth2.VerifierOption(a.verifier)}
}

func (github) user(ctx context.Context, token *oauth2.Token, _ attempt) (*auth.User, error) {
	body, err := get(ctx, token, githubAPI+"/user")
	if err != nil {
		return nil, err
	}
	var me struct {
		ID      int64  `json:"id"`
		Login   string `json:"login"`
		Name    string `json:"name"`
		Picture string `json:"avatar_url"`
	}
	claims, err := decode(body, &me)
	if err != nil {
		return nil, err
	}
	user := &auth.User{Issuer: githubIssuer, Username: me.Login, Name: me.Name, Picture: me.Picture, Claims: claims}
	if me.ID != 0 {
		user.ID = strconv.FormatInt(me.ID, 10) // not the login, which another user can take over
	}

	// The email in /user is the public one, if any, and may not be verified.
	if body, err = get(ctx, token, githubAPI+"/user/emails"); err != nil {
		return nil, fmt.Errorf("the scopes must have user:email: %w", err)
	}
	var emails []struct {
		Email    string `json:"email"`
		Primary  bool   `json:"primary"`
		Verified bool   `json:"verified"`
	}
	if err := json.Unmarshal(body, &emails); err != nil {
		return nil, fmt.Errorf("decode emails: %w", err)
	}
	for _, e := range emails {
		if e.Primary {
			user.Email, user.EmailVerified = e.Email, e.Verified
		}
	}
	return user, nil
}

// get asks the API of a provider on behalf of the user.
func get(ctx context.Context, token *oauth2.Token, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	token.SetAuthHeader(req)
	client := ctx.Value(oauth2.HTTPClient).(*http.Client) // set by Client.withHTTP
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("ask provider: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", url, err)
	}
	return body, nil
}

// decode reads the JSON object body into v, and returns all of it.
func decode(body []byte, v any) (claims map[string]any, err error) {
	if err := json.Unmarshal(body, v); err != nil {
		return nil, fmt.Errorf("decode user: %w", err)
	}
	if err := json.Unmarshal(body, &claims); err != nil {
		return nil, fmt.Errorf("decode user: %w", err)
	}
	return claims, nil
}
