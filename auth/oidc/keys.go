package oidc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-jose/go-jose/v4"
)

// refreshInterval is the least time between two reads of the keys. Without it,
// anyone could make the service flood the provider, with tokens that name keys
// that do not exist.
const refreshInterval = 10 * time.Second

var errUnknownKey = errors.New("token is signed with an unknown key")

// keySet holds the public keys of the provider (JWKS). It reads them again when a
// token names a key it does not have: that is how the provider replaces a key.
type keySet struct {
	url    string
	client *http.Client

	keys atomic.Pointer[map[string]jose.JSONWebKey] // by key ID

	mu      sync.Mutex // held while the keys are read, so that one request does it
	fetched time.Time  // guarded by mu: the last read, which may have failed
	err     error      // guarded by mu: why it failed
}

// key returns the key called id. The error is errUnknownKey, or why the keys
// cannot be read.
func (s *keySet) key(ctx context.Context, id string) (*jose.JSONWebKey, error) {
	if k, ok := s.cached(id); ok {
		return k, nil
	}
	if id == "" {
		return nil, errUnknownKey
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if k, ok := s.cached(id); ok { // another request has just read it
		return k, nil
	}
	if time.Since(s.fetched) >= refreshInterval {
		// The result is for every request: not canceled with this one.
		s.err = s.fetch(context.WithoutCancel(ctx))
		s.fetched = time.Now()
		if k, ok := s.cached(id); ok {
			return k, nil
		}
	}
	if s.err != nil {
		return nil, s.err
	}
	return nil, fmt.Errorf("%w: %q", errUnknownKey, id)
}

func (s *keySet) cached(id string) (*jose.JSONWebKey, bool) {
	keys := s.keys.Load()
	if keys == nil {
		return nil, false
	}
	k, ok := (*keys)[id]
	return &k, ok
}

// fetch reads the keys. It keeps the old ones when it fails.
func (s *keySet) fetch(ctx context.Context) error {
	var set struct {
		Keys []json.RawMessage `json:"keys"`
	}
	if err := getJSON(ctx, s.client, s.url, &set); err != nil {
		return fmt.Errorf("read keys: %w", err)
	}
	keys := make(map[string]jose.JSONWebKey, len(set.Keys))
	for _, raw := range set.Keys {
		var k jose.JSONWebKey
		if err := json.Unmarshal(raw, &k); err != nil {
			continue // of a kind that this version does not know
		}
		if k.KeyID != "" && k.IsPublic() && (k.Use == "" || k.Use == "sig") {
			keys[k.KeyID] = k
		}
	}
	if len(keys) == 0 {
		return fmt.Errorf("read keys: no usable key at %s", s.url)
	}
	s.keys.Store(&keys)
	return nil
}
