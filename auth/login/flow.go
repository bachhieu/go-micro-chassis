package login

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/oauth2"

	"github.com/bachhieu/go-micro-chassis/auth"
	"github.com/bachhieu/go-micro-chassis/contract"
)

// loginTime is how long a person may take at the provider.
const loginTime = 10 * time.Minute

// Start begins a login: set cookie, then send the browser to location.
func (c *Client) Start() (location string, cookie *http.Cookie) {
	a := attempt{state: rand.Text(), nonce: rand.Text(), verifier: oauth2.GenerateVerifier()}
	return c.oauth.AuthCodeURL(a.state, c.provider.authParams(a)...), c.cookie(a.String(), int(loginTime.Seconds()))
}

// Finish ends a login and returns who the user is. cookie is the value of the
// cookie called CookieName, and query the one of the request that the provider
// sent the browser back with. Set ClearedCookie whatever the result is: an
// attempt is for one use.
//
// The error is for the caller: a contract.ErrInvalidArgument when the login was
// not started in this browser or took too long, a contract.ErrUnauthorized when
// the user or the provider refused.
func (c *Client) Finish(ctx context.Context, cookie string, query url.Values) (*auth.User, error) {
	a, ok := parseAttempt(cookie)
	if !ok || subtle.ConstantTimeCompare([]byte(query.Get("state")), []byte(a.state)) != 1 {
		return nil, contract.ErrInvalidArgument.WithMessage("the login has expired, please start again")
	}
	if reason := query.Get("error"); reason != "" {
		return nil, contract.ErrUnauthorized.WithMessage("the login was not completed").Wrap(c.wrap(fmt.Errorf("provider answered %q", reason)))
	}
	ctx = c.withHTTP(ctx)
	token, err := c.oauth.Exchange(ctx, query.Get("code"), c.provider.tokenParams(a)...)
	if err != nil {
		return nil, c.exchangeError(err)
	}
	user, err := c.provider.user(ctx, token, a)
	if err != nil {
		return nil, contract.ErrUnavailable.Wrap(c.wrap(err))
	}
	if user.ID == "" {
		return nil, contract.ErrUnavailable.Wrap(c.wrap(errors.New("the provider did not tell the ID of the user")))
	}
	return user, nil
}

// exchangeError tells a login that the provider refuses from a provider that
// does not work and from a wrong client_id or client_secret.
func (c *Client) exchangeError(err error) error {
	err = c.wrap(fmt.Errorf("exchange code: %w", err))
	var refused *oauth2.RetrieveError
	if !errors.As(err, &refused) || refused.Response != nil && refused.Response.StatusCode >= http.StatusInternalServerError {
		return contract.ErrUnavailable.Wrap(err)
	}
	if refused.ErrorCode == "invalid_grant" || refused.ErrorCode == "bad_verification_code" { // the latter is of GitHub
		return contract.ErrUnauthorized.Wrap(err)
	}
	return contract.ErrInternal.Wrap(err)
}

func (c *Client) wrap(err error) error { return fmt.Errorf("%s.%s: %w", section, c.name, err) }

// Redirect is Start for net/http.
func (c *Client) Redirect(w http.ResponseWriter, r *http.Request) error {
	location, cookie := c.Start()
	http.SetCookie(w, cookie)
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, location, http.StatusFound)
	return nil
}

// Callback is Finish for net/http. It only writes headers: the handler answers.
func (c *Client) Callback(w http.ResponseWriter, r *http.Request) (*auth.User, error) {
	value := ""
	if cookie, err := r.Cookie(c.CookieName()); err == nil {
		value = cookie.Value
	}
	http.SetCookie(w, c.ClearedCookie())
	w.Header().Set("Cache-Control", "no-store")
	return c.Finish(r.Context(), value, r.URL.Query())
}

// CookieName returns the name of the cookie of Start. Over https, its prefix
// keeps other subdomains from setting it.
func (c *Client) CookieName() string {
	if c.secure() {
		return "__Host-login-" + c.name
	}
	return "login-" + c.name
}

// ClearedCookie returns the cookie that removes the one of Start.
func (c *Client) ClearedCookie() *http.Cookie { return c.cookie("", -1) }

func (c *Client) cookie(value string, maxAge int) *http.Cookie {
	return &http.Cookie{ //nolint:gosec // Secure is off only for http on localhost
		Name: c.CookieName(), Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: c.secure(),
		SameSite: http.SameSiteLaxMode, // not Strict: the browser comes back from another site
	}
}

func (c *Client) secure() bool { return strings.HasPrefix(c.cfg.RedirectURL, "https:") }

// attempt is one login. It is kept in a cookie, so that only the browser that
// started the login can end it.
type attempt struct {
	state    string // comes back in the URL of the callback
	nonce    string // comes back in the ID token
	verifier string // PKCE: whoever steals the code cannot use it
}

func (a attempt) String() string { return a.state + "." + a.nonce + "." + a.verifier }

func parseAttempt(s string) (attempt, bool) {
	parts := strings.Split(s, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return attempt{}, false
	}
	return attempt{state: parts[0], nonce: parts[1], verifier: parts[2]}, true
}
