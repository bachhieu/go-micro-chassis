package crypto

import (
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"

	"github.com/bachhieu/go-micro-chassis/config"
)

// section is the config section of Load.
const section = "crypto"

// keySize is the size of an AES-256 key.
const keySize = 32

// keyID is what the name of a key may be: it is a part of the encrypted text,
// between dots.
var keyID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)

// Config is the config section crypto. There is no default key: a service that
// has none does not start.
type Config struct {
	// ActiveKey is the name of the key that encrypts. Required.
	ActiveKey string `koanf:"active_key"`
	// Keys are the keys by name, each 32 random bytes in base64, as
	// "openssl rand -base64 32" prints them. A key that no longer encrypts stays
	// here as long as something encrypted with it is left.
	Keys map[string]config.Secret `koanf:"keys"`
}

// Validate reports a config that cannot work. Its errors never quote a key.
func (c Config) Validate() error {
	_, err := c.decode()
	return err
}

// decode returns the bytes of every key.
func (c Config) decode() (map[string][]byte, error) {
	var errs []error
	if c.ActiveKey == "" {
		errs = append(errs, errors.New("active_key is required"))
	} else if _, ok := c.Keys[c.ActiveKey]; !ok {
		errs = append(errs, fmt.Errorf("active_key %q is not in keys", c.ActiveKey))
	}
	keys := make(map[string][]byte, len(c.Keys))
	for _, id := range slices.Sorted(maps.Keys(c.Keys)) {
		if !keyID.MatchString(id) {
			errs = append(errs, fmt.Errorf("key %q: the name must be 1 to 32 letters, digits, - or _", id))
			continue
		}
		key, err := base64.StdEncoding.DecodeString(c.Keys[id].Reveal())
		if err != nil || len(key) != keySize { // err would quote a part of the key
			errs = append(errs, fmt.Errorf("key %q must be %d bytes in base64 (openssl rand -base64 32)", id, keySize))
			continue
		}
		keys[id] = key
	}
	return keys, errors.Join(errs...)
}
