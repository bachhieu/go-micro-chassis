package oidc

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/contract"
)

func TestMain(m *testing.M) { chassistest.VerifyTestMain(m) }

// Making a key is slow: the tests share two.
var keyA, keyB = sync.OnceValue(newKey), sync.OnceValue(newKey)

func newKey() *rsa.PrivateKey {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return k
}

// fakeProvider answers as the realm shop of Keycloak.
type fakeProvider struct {
	url   string
	reads atomic.Int32 // of the keys

	mu   sync.Mutex
	keys map[string]*rsa.PrivateKey // guarded by mu: the published keys
	down bool                       // guarded by mu
}

func newFakeProvider() *fakeProvider {
	return &fakeProvider{url: "http://sso.test", keys: map[string]*rsa.PrivateKey{"a": keyA()}}
}

func (p *fakeProvider) issuer() string { return p.url + "/realms/shop" }

func (p *fakeProvider) set(keys map[string]*rsa.PrivateKey, down bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.keys, p.down = keys, down
}

func (p *fakeProvider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.down {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	switch r.URL.Path {
	case "/realms/shop/.well-known/openid-configuration":
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": p.issuer(), "jwks_uri": p.url + "/certs"})
	case "/certs":
		p.reads.Add(1)
		keys := []any{
			map[string]string{"kty": "new-kind", "kid": "x"},
			jose.JSONWebKey{KeyID: "encryption", Use: "enc", Key: keyB().Public()},
		}
		for id, k := range p.keys {
			keys = append(keys, jose.JSONWebKey{KeyID: id, Use: "sig", Algorithm: "RS256", Key: k.Public()})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": keys})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// RoundTrip answers without a network, for the tests with a fake clock.
func (p *fakeProvider) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	p.ServeHTTP(w, r)
	return w.Result(), nil
}

// start serves p and sets the process config: its tests are not parallel.
func (p *fakeProvider) start(t *testing.T) *Verifier {
	t.Helper()
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	p.url = srv.URL
	setConfig(t, map[string]any{"issuer": p.issuer(), "audience": "orders"})
	v := New()
	t.Cleanup(func() { _ = v.Stop(context.Background()) })
	return v
}

func setConfig(t *testing.T, section map[string]any) {
	t.Helper()
	c, err := config.New(config.WithOverrides(map[string]any{"auth": map[string]any{"oidc": section}}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(config.ReplaceCfg(c))
}

// claims are those of an access token of Keycloak, with changes; nil removes one.
func (p *fakeProvider) claims(changes map[string]any) map[string]any {
	now := time.Now()
	c := map[string]any{
		"iss": p.issuer(), "sub": "42", "aud": []string{"account", "orders"}, "typ": "Bearer", "azp": "web",
		"iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(),
		"preferred_username": "an",
		"realm_access":       map[string]any{"roles": []string{"user"}},
		"resource_access": map[string]any{
			"orders":  map[string]any{"roles": []string{"order-admin"}},
			"billing": map[string]any{"roles": []string{"billing-admin"}},
		},
	}
	maps.Copy(c, changes)
	maps.DeleteFunc(c, func(_ string, v any) bool { return v == nil })
	return c
}

func sign(t *testing.T, alg jose.SignatureAlgorithm, key any, id string, claims map[string]any) string {
	t.Helper()
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: alg, Key: key}, (&jose.SignerOptions{}).WithHeader("kid", id))
	if err != nil {
		t.Fatal(err)
	}
	token, err := jwt.Signed(signer).Claims(claims).Serialize()
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func TestModuleContract(t *testing.T) {
	newFakeProvider().start(t)
	chassistest.RunModuleContract(t, func(testing.TB) app.Module { return New() })
}

func TestAuthenticate(t *testing.T) {
	ctx := context.Background()
	p := newFakeProvider()
	v := p.start(t)
	signed := func(changes map[string]any) string { return sign(t, jose.RS256, keyA(), "a", p.claims(changes)) }
	good := signed(nil)
	if _, err := v.Authenticate(ctx, good); !errors.Is(err, contract.ErrUnavailable) {
		t.Errorf("before Init: %v, want ErrUnavailable", err)
	}
	if err := v.Init(ctx); err != nil {
		t.Fatal(err)
	}

	user, err := v.Authenticate(ctx, good)
	if err != nil {
		t.Fatal(err)
	}
	if user.ID != "42" || user.Issuer != p.issuer() || user.Username != "an" || !slices.Equal(user.Roles, []string{"user", "order-admin"}) {
		t.Errorf("user = %+v", user)
	}

	ago := func(d time.Duration) int64 { return time.Now().Add(-d).Unix() }
	parts := strings.Split(good, ".")
	otherClaims := strings.Split(signed(map[string]any{"sub": "1"}), ".")[1]
	for name, token := range map[string]string{
		"not a JWT":           "abc",
		"changed claims":      parts[0] + "." + otherClaims + "." + parts[2],
		"no signature":        "eyJhbGciOiJub25lIn0." + parts[1] + ".",
		"another key":         sign(t, jose.RS256, keyB(), "a", p.claims(nil)),
		"unknown key":         sign(t, jose.RS256, keyB(), "b", p.claims(nil)),
		"no key ID":           sign(t, jose.RS256, keyA(), "", p.claims(nil)),
		"encryption key":      sign(t, jose.RS256, keyB(), "encryption", p.claims(nil)),
		"symmetric algorithm": sign(t, jose.HS256, keyA().N.Bytes(), "a", p.claims(nil)),
		"expired":             signed(map[string]any{"exp": ago(time.Minute)}),
		"never expires":       signed(map[string]any{"exp": nil}),
		"not valid yet":       signed(map[string]any{"nbf": ago(-time.Hour)}),
		"other issuer":        signed(map[string]any{"iss": p.url + "/realms/other"}),
		"other audience":      signed(map[string]any{"aud": "account"}),
		"no audience":         signed(map[string]any{"aud": nil}),
		"no subject":          signed(map[string]any{"sub": nil}),
		"ID token":            signed(map[string]any{"typ": "ID"}),
	} {
		if user, err := v.Authenticate(ctx, token); !errors.Is(err, contract.ErrUnauthorized) {
			t.Errorf("%s: user = %+v, %v; want ErrUnauthorized", name, user, err)
		}
	}
	for name, token := range map[string]string{
		"just expired":      signed(map[string]any{"exp": ago(10 * time.Second)}),
		"no type":           signed(map[string]any{"typ": nil}),
		"one audience":      signed(map[string]any{"aud": "orders"}),
		"another algorithm": sign(t, jose.PS512, keyA(), "a", p.claims(nil)),
	} {
		if _, err := v.Authenticate(ctx, token); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}

	p.set(nil, true)
	if _, err := v.Authenticate(ctx, good); err != nil {
		t.Errorf("provider down: %v, want the known key to work", err)
	}
	if err := v.Check(ctx); err != nil {
		t.Errorf("provider down: Check = %v", err)
	}
}

func TestInitFails(t *testing.T) {
	ctx := context.Background()
	p := newFakeProvider()
	p.start(t)
	for want, section := range map[string]map[string]any{
		"audience is required":      {"issuer": p.issuer()},
		"issuer must be a URL":      {"issuer": "sso.test", "audience": "orders"},
		"timeout must be > 0":       {"issuer": p.issuer(), "audience": "orders", "timeout": "0s"},
		"404 Not Found":             {"issuer": p.url + "/realms/other", "audience": "orders"},
		"the provider calls itself": {"issuer": p.issuer() + "/", "audience": "orders"},
	} {
		setConfig(t, section)
		v := New()
		if err := v.Init(ctx); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Init = %v, want %q", err, want)
		}
		_ = v.Stop(ctx)
	}
}

func TestKeysAreReadAgainForNewKey(t *testing.T) {
	t.Parallel()
	a, b := keyA(), keyB()
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		p := newFakeProvider()
		s := &keySet{url: p.url + "/certs", client: &http.Client{Transport: p}}
		if err := s.fetch(ctx); err != nil {
			t.Fatal(err)
		}
		// Tokens with made-up keys do not flood the provider.
		for range 20 {
			if _, err := s.key(ctx, "b"); !errors.Is(err, errUnknownKey) {
				t.Fatalf("key b = %v, want errUnknownKey", err)
			}
		}
		if n := p.reads.Load(); n != 2 {
			t.Errorf("read %d times, want 2: at the start and for the first unknown key", n)
		}

		// The provider is down when the next one comes: not the fault of the token.
		p.set(nil, true)
		time.Sleep(refreshInterval)
		for range 2 {
			if _, err := s.key(ctx, "b"); err == nil || errors.Is(err, errUnknownKey) {
				t.Errorf("provider down: key b = %v, want why the keys cannot be read", err)
			}
		}
		if _, err := s.key(ctx, "a"); err != nil {
			t.Errorf("provider down: key a = %v", err)
		}

		// It is back with a new key. Many ask at once, from requests already gone.
		p.set(map[string]*rsa.PrivateKey{"a": a, "b": b}, false)
		time.Sleep(refreshInterval)
		before := p.reads.Load()
		gone, cancel := context.WithCancel(ctx)
		cancel()
		var wg sync.WaitGroup
		for range 10 {
			wg.Go(func() {
				if _, err := s.key(gone, "b"); err != nil {
					t.Errorf("new key b = %v", err)
				}
			})
		}
		wg.Wait()
		if n := p.reads.Load() - before; n != 1 {
			t.Errorf("read %d times for 10 requests, want 1", n)
		}
	})
}

func TestFetchRefusesBadAnswer(t *testing.T) {
	t.Parallel()
	for _, body := range []answer{"<html>", `{"keys":[]}`, `{"keys":[{"kty":"new-kind","kid":"x"}]}`} {
		s := &keySet{url: "http://sso.test/certs", client: &http.Client{Transport: body}}
		if err := s.fetch(context.Background()); err == nil {
			t.Errorf("fetch of %s did not fail", body)
		}
	}
}

// answer is a transport that answers 200 with itself.
type answer string

func (a answer) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(a)))}, nil
}
