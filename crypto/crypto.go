// Package crypto encrypts data that a service stores, hashes passwords and
// signs messages such as webhooks. It has one safe way to do each, and no
// option to pick a weaker one.
//
//	keys, err := crypto.Load() // reads section "crypto"; no key, no start
//	if err != nil {
//		return err
//	}
//	stored, err := keys.Encrypt([]byte(phone))
//	phone, err := keys.Decrypt(stored)
//
// To replace a key, add the new one and make it active_key. What the old one
// encrypted can still be read while it stays in the config; NeedsRotation tells
// what to encrypt again before it is removed.
package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"github.com/bachhieu/go-micro-chassis/config"
)

// version starts every encrypted text, so that the format can change later.
const version = "v1"

// Errors of Decrypt. They do not tell what is wrong with the text.
var (
	// ErrDecrypt means the text was not made by Encrypt, or was changed since.
	ErrDecrypt = errors.New("crypto: cannot decrypt")
	// ErrUnknownKey means the text was encrypted with a key that is not in the
	// config.
	ErrUnknownKey = errors.New("crypto: unknown key")
)

// Keys encrypts with the active key and decrypts with any of them, using
// AES-256-GCM. It is safe for concurrent use.
type Keys struct {
	active string
	aeads  map[string]cipher.AEAD
}

// Load returns the keys of the config section crypto.
func Load() (*Keys, error) {
	var cfg Config
	if err := config.UnmarshalKey(section, &cfg); err != nil {
		return nil, fmt.Errorf("crypto: %w", err)
	}
	return New(cfg)
}

// New returns the keys of cfg.
func New(cfg Config) (*Keys, error) {
	keys, err := cfg.decode()
	if err != nil {
		return nil, fmt.Errorf("crypto: %w", err)
	}
	k := &Keys{active: cfg.ActiveKey, aeads: make(map[string]cipher.AEAD, len(keys))}
	for id, key := range keys {
		block, err := aes.NewCipher(key)
		if err != nil {
			return nil, fmt.Errorf("crypto: key %q: %w", id, err)
		}
		if k.aeads[id], err = cipher.NewGCMWithRandomNonce(block); err != nil {
			return nil, fmt.Errorf("crypto: key %q: %w", id, err)
		}
	}
	return k, nil
}

// Encrypt returns plaintext encrypted with the active key, as
// "v1.<key>.<base64>": text that fits in a database column, a URL or a header.
// The same plaintext gives another result each time, so the result cannot be
// searched for. Replace a key before it has encrypted 4 billion texts.
func (k *Keys) Encrypt(plaintext []byte) string {
	header := version + "." + k.active + "."
	sealed := k.aeads[k.active].Seal(nil, nil, plaintext, []byte(header)) //nolint:gosec // the AEAD makes a random nonce
	return header + base64.RawURLEncoding.EncodeToString(sealed)
}

// Decrypt returns what Encrypt was given, ErrUnknownKey or ErrDecrypt.
func (k *Keys) Decrypt(text string) ([]byte, error) {
	id, encoded, err := split(text)
	if err != nil {
		return nil, err
	}
	aead, ok := k.aeads[id]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownKey, id)
	}
	sealed, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return nil, ErrDecrypt
	}
	plaintext, err := aead.Open(nil, nil, sealed, []byte(version+"."+id+"."))
	if err != nil {
		return nil, ErrDecrypt
	}
	return plaintext, nil
}

// NeedsRotation reports whether text was encrypted with another key than the
// active one.
func (k *Keys) NeedsRotation(text string) bool {
	id, _, err := split(text)
	return err == nil && id != k.active
}

// split returns the key name and the base64 part of an encrypted text.
func split(text string) (id, encoded string, err error) {
	parts := strings.Split(text, ".")
	if len(parts) != 3 || parts[0] != version || !keyID.MatchString(parts[1]) {
		return "", "", ErrDecrypt
	}
	return parts[1], parts[2], nil
}
