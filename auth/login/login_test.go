package login

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/auth"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/contract"
)

func TestMain(m *testing.M) { chassistest.VerifyTestMain(m) }

const secret = "test-client-secret"

// Making a key is slow: the tests share one.
var signingKey = sync.OnceValue(func() *rsa.PrivateKey {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return k
})

// fakeKeycloak is a realm in which the user has already logged in: authorize
// returns the query of the callback at once.
type fakeKeycloak struct {
	url      string
	idClaims map[string]any // changes to the ID token; nil removes a claim
	noID     bool           // answer without an ID token
	opaque   bool           // answer with an access token that is not a JWT

	mu        sync.Mutex
	nonce     string // guarded by mu, like challenge: those of the last authorize
	challenge string
}

func newFakeKeycloak(t *testing.T) *fakeKeycloak {
	t.Helper()
	k := &fakeKeycloak{}
	srv := httptest.NewServer(k)
	t.Cleanup(srv.Close)
	k.url = srv.URL
	return k
}

func (k *fakeKeycloak) authorize(t *testing.T, location string) url.Values {
	t.Helper()
	u, err := url.Parse(location)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("client_id") != "web" || q.Get("redirect_uri") != "http://localhost/callback" {
		t.Errorf("authorize URL = %s", location)
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.nonce, k.challenge = q.Get("nonce"), q.Get("code_challenge")
	return url.Values{"state": {q.Get("state")}, "code": {"good"}}
}

func (k *fakeKeycloak) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": k.url, "jwks_uri": k.url + "/certs", "token_endpoint": k.url + "/token",
			"authorization_endpoint":                k.url + "/auth",
			"id_token_signing_alg_values_supported": []string{"RS256", "HS256"},
		})
	case "/certs":
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{KeyID: "a", Use: "sig", Key: signingKey().Public()}}})
	case "/token":
		k.token(w, r)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (k *fakeKeycloak) token(w http.ResponseWriter, r *http.Request) {
	k.mu.Lock()
	defer k.mu.Unlock()
	id, password, ok := r.BasicAuth()
	if !ok {
		id, password = r.FormValue("client_id"), r.FormValue("client_secret")
	}
	sum := sha256.Sum256([]byte(r.FormValue("code_verifier")))
	switch {
	case r.FormValue("code") == "down":
		w.WriteHeader(http.StatusBadGateway)
		return
	case id != "web" || password != secret:
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unauthorized_client"}`))
		return
	case r.FormValue("code") != "good" || base64.RawURLEncoding.EncodeToString(sum[:]) != k.challenge:
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
		return
	}
	expiry := time.Now().Add(time.Minute).Unix()
	claims := map[string]any{
		"iss": k.url, "sub": "42", "aud": "web", "exp": expiry, "nonce": k.nonce,
		"name": "An", "email": "an@example.com", "email_verified": true,
	}
	maps.Copy(claims, k.idClaims)
	answer := map[string]any{
		"token_type": "Bearer",
		"id_token":   signToken(claims),
		"access_token": signToken(map[string]any{
			"iss": k.url, "sub": "42", "aud": "account", "exp": expiry,
			"realm_access":    map[string]any{"roles": []string{"user"}},
			"resource_access": map[string]any{"web": map[string]any{"roles": []string{"editor"}}},
		}),
	}
	if k.noID {
		delete(answer, "id_token")
	}
	if k.opaque {
		answer["access_token"] = "opaque"
	}
	_ = json.NewEncoder(w).Encode(answer)
}

func signToken(claims map[string]any) string {
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: signingKey()}, (&jose.SignerOptions{}).WithHeader("kid", "a"))
	if err != nil {
		panic(err)
	}
	token, err := jwt.Signed(signer).Claims(claims).Serialize()
	if err != nil {
		panic(err)
	}
	return token
}

func testConfig(provider, issuer string) ClientConfig {
	cfg := DefaultClientConfig()
	cfg.Provider, cfg.Issuer = provider, issuer
	cfg.ClientID, cfg.ClientSecret = "web", secret
	cfg.RedirectURL = "http://localhost/callback"
	return cfg
}

func newClient(t *testing.T, cfg ClientConfig) *Client {
	t.Helper()
	c, err := New(context.Background(), "sso", cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

// logIn goes through both routes as a browser does.
func logIn(t *testing.T, c *Client, callback func(location string) url.Values) (*auth.User, error) {
	t.Helper()
	location, cookie := c.Start()
	return c.Finish(context.Background(), cookie.Value, callback(location))
}

func TestLoginWithOpenID(t *testing.T) {
	t.Parallel()
	for provider, roles := range map[string][]string{ProviderKeycloak: {"user", "editor"}, ProviderOIDC: nil} {
		k := newFakeKeycloak(t)
		c := newClient(t, testConfig(provider, k.url))
		user, err := logIn(t, c, func(location string) url.Values { return k.authorize(t, location) })
		if err != nil {
			t.Fatalf("%s: %v", provider, err)
		}
		if user.Issuer != k.url || user.ID != "42" || user.Name != "An" || user.Email != "an@example.com" || !user.EmailVerified {
			t.Errorf("%s: user = %+v", provider, user)
		}
		if !slices.Equal(user.Roles, roles) {
			t.Errorf("%s: roles = %v, want %v", provider, user.Roles, roles)
		}
	}
}

func TestFinishRefusesBadCallback(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	k := newFakeKeycloak(t)
	c := newClient(t, testConfig(ProviderKeycloak, k.url))
	location, cookie := c.Start()
	good := k.authorize(t, location)
	_, other := c.Start()
	with := func(key, value string) url.Values {
		q := maps.Clone(good)
		q.Set(key, value)
		return q
	}
	for name, tt := range map[string]struct {
		cookie string
		query  url.Values
		want   error
	}{
		"no cookie":                {"", good, contract.ErrInvalidArgument},
		"cookie of another login":  {other.Value, good, contract.ErrInvalidArgument},
		"cookie of no login":       {"..", url.Values{}, contract.ErrInvalidArgument},
		"no state":                 {cookie.Value, url.Values{"code": {"good"}}, contract.ErrInvalidArgument},
		"other state":              {cookie.Value, with("state", "x"), contract.ErrInvalidArgument},
		"user refused":             {cookie.Value, with("error", "access_denied"), contract.ErrUnauthorized},
		"bad code":                 {cookie.Value, with("code", "bad"), contract.ErrUnauthorized},
		"no code":                  {cookie.Value, with("code", ""), contract.ErrUnauthorized},
		"stolen code, no verifier": {good.Get("state") + ".nonce.verifier", good, contract.ErrUnauthorized},
		"provider down":            {cookie.Value, with("code", "down"), contract.ErrUnavailable},
	} {
		user, err := c.Finish(ctx, tt.cookie, tt.query)
		if !errors.Is(err, tt.want) {
			t.Errorf("%s: user = %+v, %v; want %v", name, user, err, tt.want)
		}
	}

	cfg := testConfig(ProviderKeycloak, k.url)
	cfg.ClientSecret = "wrong"
	_, err := logIn(t, newClient(t, cfg), func(location string) url.Values { return k.authorize(t, location) })
	if !errors.Is(err, contract.ErrInternal) { // logged, and not the fault of the user
		t.Errorf("wrong client secret: %v, want ErrInternal", err)
	}
}

func TestFinishRefusesBadToken(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*fakeKeycloak){
		"no ID token":         func(k *fakeKeycloak) { k.noID = true },
		"another client":      func(k *fakeKeycloak) { k.idClaims = map[string]any{"aud": "other"} },
		"another issuer":      func(k *fakeKeycloak) { k.idClaims = map[string]any{"iss": "https://evil.test"} },
		"another login":       func(k *fakeKeycloak) { k.idClaims = map[string]any{"nonce": "x"} },
		"expired":             func(k *fakeKeycloak) { k.idClaims = map[string]any{"exp": 1} },
		"no user":             func(k *fakeKeycloak) { k.idClaims = map[string]any{"sub": ""} },
		"opaque access token": func(k *fakeKeycloak) { k.opaque = true },
	} {
		k := newFakeKeycloak(t)
		change(k)
		c := newClient(t, testConfig(ProviderKeycloak, k.url))
		user, err := logIn(t, c, func(location string) url.Values { return k.authorize(t, location) })
		if !errors.Is(err, contract.ErrUnavailable) {
			t.Errorf("%s: user = %+v, %v; want ErrUnavailable", name, user, err)
		}
	}
}

// fakeAPI answers as GitHub and Facebook, without a network.
type fakeAPI map[string]string // answers by host and path

func (f fakeAPI) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	w.Header().Set("Content-Type", "application/json")
	body, ok := f[r.URL.Host+r.URL.Path]
	isToken := strings.HasSuffix(r.URL.Path, "/access_token")
	switch {
	case !ok:
		w.WriteHeader(http.StatusNotFound)
	case isToken && (r.FormValue("client_secret") != secret || r.FormValue("code") != "good"):
		w.WriteHeader(http.StatusBadRequest)
	case !isToken && r.Header.Get("Authorization") != "Bearer token-1":
		w.WriteHeader(http.StatusUnauthorized)
	default:
		_, _ = w.WriteString(body)
	}
	return w.Result(), nil
}

// callback is what the provider sends the browser back with.
func callback(location string) url.Values {
	u, _ := url.Parse(location)
	return url.Values{"state": {u.Query().Get("state")}, "code": {"good"}}
}

const token = `{"access_token":"token-1","token_type":"bearer"}`

func TestLoginWithGitHub(t *testing.T) {
	t.Parallel()
	const user, emails = `{"id":7,"login":"an","name":"An","avatar_url":"https://a/7","email":"public@example.com"}`,
		`[{"email":"old@example.com","verified":true},{"email":"an@example.com","primary":true,"verified":true}]`
	c := newClient(t, testConfig(ProviderGitHub, ""))
	c.http.Transport = fakeAPI{"github.com/login/oauth/access_token": token, "api.github.com/user": user, "api.github.com/user/emails": emails}
	got, err := logIn(t, c, callback)
	if err != nil {
		t.Fatal(err)
	}
	if got.Issuer != "https://github.com" || got.ID != "7" || got.Username != "an" || got.Picture != "https://a/7" || got.Email != "an@example.com" || !got.EmailVerified {
		t.Errorf("user = %+v", got)
	}
	if location, _ := c.Start(); !strings.Contains(location, "code_challenge=") {
		t.Errorf("no PKCE in %s", location)
	}

	// It answers a bad code with 200.
	c.http.Transport = fakeAPI{"github.com/login/oauth/access_token": `{"error":"bad_verification_code"}`}
	if _, err := logIn(t, c, callback); !errors.Is(err, contract.ErrUnauthorized) {
		t.Errorf("bad code: %v, want ErrUnauthorized", err)
	}
	c.http.Transport = fakeAPI{"github.com/login/oauth/access_token": token, "api.github.com/user": user}
	if _, err := logIn(t, c, callback); !errors.Is(err, contract.ErrUnavailable) {
		t.Errorf("no emails: %v, want ErrUnavailable", err)
	}
	c.http.Transport = fakeAPI{"github.com/login/oauth/access_token": token, "api.github.com/user": `{}`, "api.github.com/user/emails": emails}
	if _, err := logIn(t, c, callback); !errors.Is(err, contract.ErrUnavailable) {
		t.Errorf("no user ID: %v, want ErrUnavailable", err)
	}
}

func TestLoginWithFacebook(t *testing.T) {
	t.Parallel()
	c := newClient(t, testConfig(ProviderFacebook, ""))
	c.http.Transport = fakeAPI{
		"graph.facebook.com/v26.0/oauth/access_token": token,
		"graph.facebook.com/v26.0/me":                 `{"id":"9","name":"An","email":"an@example.com","picture":{"data":{"url":"https://p/9"}}}`,
	}
	got, err := logIn(t, c, callback)
	if err != nil {
		t.Fatal(err)
	}
	if got.Issuer != "https://www.facebook.com" || got.ID != "9" || got.Email != "an@example.com" || got.EmailVerified || got.Picture != "https://p/9" {
		t.Errorf("user = %+v", got)
	}
}

func TestRedirectAndCallback(t *testing.T) {
	t.Parallel()
	k := newFakeKeycloak(t)
	c := newClient(t, testConfig(ProviderKeycloak, k.url))
	w := httptest.NewRecorder()
	if err := c.Redirect(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/login", nil)); err != nil {
		t.Fatal(err)
	}
	cookies := w.Result().Cookies()
	if w.Code != http.StatusFound || len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteLaxMode || cookies[0].MaxAge != 600 {
		t.Fatalf("answer = %d, cookies %v", w.Code, cookies)
	}

	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/callback?"+k.authorize(t, w.Header().Get("Location")).Encode(), nil)
	r.AddCookie(cookies[0])
	w = httptest.NewRecorder()
	if user, err := c.Callback(w, r); err != nil || user.ID != "42" {
		t.Errorf("Callback = %+v, %v", user, err)
	}
	if cookies := w.Result().Cookies(); len(cookies) != 1 || cookies[0].Name != "login-sso" || cookies[0].MaxAge != -1 {
		t.Errorf("cookies after the login = %v", cookies)
	}
	if _, err := c.Callback(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, r.URL.String(), nil)); !errors.Is(err, contract.ErrInvalidArgument) {
		t.Errorf("another browser: %v, want ErrInvalidArgument", err)
	}
}

func TestCookieOverHTTPSIsHostOnly(t *testing.T) {
	t.Parallel()
	cfg := testConfig(ProviderGitHub, "")
	cfg.RedirectURL, cfg.Scopes = "https://shop.example.com/callback", []string{"read:user"}
	c := newClient(t, cfg)
	location, cookie := c.Start()
	if cookie.Name != "__Host-login-sso" || !cookie.Secure || cookie.Path != "/" || cookie.Domain != "" {
		t.Errorf("cookie = %v", cookie)
	}
	if !strings.Contains(location, "scope=read%3Auser&") {
		t.Errorf("scopes of the config are not in %s", location)
	}
}

func TestValidateRefusesBadConfig(t *testing.T) {
	t.Parallel()
	for want, change := range map[string]func(*ClientConfig){
		`provider "zalo" must be`: func(c *ClientConfig) { c.Provider = "zalo" },
		"issuer must be a URL":    func(c *ClientConfig) { c.Issuer = "" },
		"issuer is not for":       func(c *ClientConfig) { c.Provider = ProviderGoogle },
		"client_id and":           func(c *ClientConfig) { c.ClientID = "" },
		"client_secret are":       func(c *ClientConfig) { c.ClientSecret = "" },
		"redirect_url must be":    func(c *ClientConfig) { c.RedirectURL = "http://shop.example.com/callback" },
		"timeout must be > 0":     func(c *ClientConfig) { c.Timeout = 0 },
	} {
		cfg := testConfig(ProviderKeycloak, "https://sso.example.com/realms/shop")
		change(&cfg)
		if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), secret) {
			t.Errorf("error = %v, want %q", err, want)
		}
	}
	if _, err := New(context.Background(), "a b", testConfig(ProviderGitHub, "")); err == nil {
		t.Error("New with a space in the name did not fail")
	}
}

// setConfig replaces the process config: its tests are not parallel.
func setConfig(t *testing.T, issuer string) {
	t.Helper()
	common := map[string]any{"client_id": "web", "client_secret": secret, "redirect_url": "http://localhost/callback"}
	keycloak, github := maps.Clone(common), maps.Clone(common)
	keycloak["provider"], keycloak["issuer"], github["provider"] = "keycloak", issuer, "github"
	c, err := config.New(config.WithOverrides(map[string]any{"auth": map[string]any{"login": map[string]any{"staff": keycloak, "github": github}}}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(config.ReplaceCfg(c))
}

func TestModuleContract(t *testing.T) {
	setConfig(t, newFakeKeycloak(t).url)
	chassistest.RunModuleContract(t, func(testing.TB) app.Module { return Module() })
}

func TestGetClient(t *testing.T) {
	ctx := context.Background()
	setConfig(t, newFakeKeycloak(t).url)
	if _, err := GetClient("staff"); !errors.Is(err, ErrClientNotReady) {
		t.Errorf("before Init: %v, want ErrClientNotReady", err)
	}
	if err := Module().Init(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = Module().Stop(ctx) })
	if err := Module().Check(ctx); err != nil {
		t.Errorf("Check = %v", err)
	}
	if c, err := GetClient("staff"); err != nil || c.CookieName() != "login-staff" {
		t.Errorf("GetClient = %v, %v", c, err)
	}
	if _, err := GetClient("other"); !errors.Is(err, ErrClientNotFound) {
		t.Errorf("unknown name: %v, want ErrClientNotFound", err)
	}

	setConfig(t, "http://127.0.0.1:1")
	if err := Module().Init(ctx); err == nil || !strings.Contains(err.Error(), `client "staff"`) || strings.Contains(err.Error(), secret) {
		t.Errorf("provider down: Init = %v, want an error that names the client", err)
	}
}
