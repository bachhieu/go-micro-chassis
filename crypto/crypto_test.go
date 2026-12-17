package crypto_test

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/crypto"
)

// secretKey returns a key made of one repeated letter.
func secretKey(letter string) config.Secret {
	return config.Secret(base64.StdEncoding.EncodeToString([]byte(strings.Repeat(letter, 32))))
}

func newKeys(t *testing.T, active string, keys map[string]config.Secret) *crypto.Keys {
	t.Helper()
	k, err := crypto.New(crypto.Config{ActiveKey: active, Keys: keys})
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestDecryptReturnsWhatWasEncrypted(t *testing.T) {
	t.Parallel()
	k := newKeys(t, "k1", map[string]config.Secret{"k1": secretKey("a")})
	for _, want := range []string{"", "0912345678", "tiếng Việt"} {
		text := k.Encrypt([]byte(want))
		if !strings.HasPrefix(text, "v1.k1.") || want != "" && strings.Contains(text, want) {
			t.Errorf("Encrypt(%q) = %q", want, text)
		}
		if text == k.Encrypt([]byte(want)) {
			t.Errorf("Encrypt(%q) gave the same text twice", want)
		}
		if got, err := k.Decrypt(text); err != nil || string(got) != want {
			t.Errorf("Decrypt = %q, %v; want %q", got, err, want)
		}
	}
}

func TestOldKeyStillDecrypts(t *testing.T) {
	t.Parallel()
	old := newKeys(t, "k1", map[string]config.Secret{"k1": secretKey("a")}).Encrypt([]byte("x"))
	k := newKeys(t, "k2", map[string]config.Secret{"k1": secretKey("a"), "k2": secretKey("b")})
	if got, err := k.Decrypt(old); err != nil || string(got) != "x" {
		t.Errorf("Decrypt = %q, %v; want x", got, err)
	}
	if !k.NeedsRotation(old) || k.NeedsRotation(k.Encrypt([]byte("x"))) {
		t.Error("NeedsRotation must be true for the old key only")
	}
	if _, err := newKeys(t, "k2", map[string]config.Secret{"k2": secretKey("b")}).Decrypt(old); !errors.Is(err, crypto.ErrUnknownKey) {
		t.Errorf("Decrypt without the old key = %v, want ErrUnknownKey", err)
	}
}

func TestDecryptRefusesChangedText(t *testing.T) {
	t.Parallel()
	// Both names hold the same key: only the header tells them apart.
	k := newKeys(t, "k1", map[string]config.Secret{"k1": secretKey("a"), "k2": secretKey("a")})
	text := k.Encrypt([]byte("amount=1"))
	last := "A"
	if text[len(text)-2:len(text)-1] == last {
		last = "B"
	}
	for name, changed := range map[string]string{
		"empty":       "",
		"plain text":  "amount=1",
		"version":     "v2" + text[2:],
		"key name":    strings.Replace(text, ".k1.", ".k2.", 1),
		"one letter":  text[:len(text)-2] + last + text[len(text)-1:],
		"too short":   "v1.k1.AAAA",
		"not base64":  "v1.k1.***",
		"longer text": text + ".x",
	} {
		if got, err := k.Decrypt(changed); !errors.Is(err, crypto.ErrDecrypt) {
			t.Errorf("%s: Decrypt = %q, %v; want ErrDecrypt", name, got, err)
		}
	}
}

func TestNewRefusesBadConfig(t *testing.T) {
	t.Parallel()
	const short = "c2hvcnQtc2VjcmV0" // "short-secret"
	good := secretKey("a")
	for name, cfg := range map[string]crypto.Config{
		"no key":         {},
		"no active key":  {Keys: map[string]config.Secret{"k1": good}},
		"unknown active": {ActiveKey: "k2", Keys: map[string]config.Secret{"k1": good}},
		"empty key":      {ActiveKey: "k1", Keys: map[string]config.Secret{"k1": ""}},
		"short key":      {ActiveKey: "k1", Keys: map[string]config.Secret{"k1": short}},
		"not base64":     {ActiveKey: "k1", Keys: map[string]config.Secret{"k1": short + "!"}},
		"dot in name":    {ActiveKey: "k.1", Keys: map[string]config.Secret{"k.1": good}},
	} {
		_, err := crypto.New(cfg)
		if err == nil {
			t.Errorf("%s: New did not fail", name)
		} else if strings.Contains(err.Error(), short) {
			t.Errorf("%s: the error holds the key: %v", name, err)
		}
	}
}

// TestLoadReadsSection replaces the process config: not parallel.
func TestLoadReadsSection(t *testing.T) {
	for name, tt := range map[string]struct {
		section map[string]any
		ok      bool
	}{
		"key":    {map[string]any{"active_key": "k1", "keys": map[string]any{"k1": secretKey("a").Reveal()}}, true},
		"no key": {map[string]any{}, false},
	} {
		c, err := config.New(config.WithOverrides(map[string]any{"crypto": tt.section}))
		if err != nil {
			t.Fatal(err)
		}
		restore := config.ReplaceCfg(c)
		_, err = crypto.Load()
		restore()
		if (err == nil) != tt.ok {
			t.Errorf("%s: Load = %v, want ok = %v", name, err, tt.ok)
		}
	}
}

func TestVerifyPassword(t *testing.T) {
	t.Parallel()
	longest := strings.Repeat("a", crypto.MaxPasswordBytes)
	hash, err := crypto.HashPassword(longest)
	if err != nil {
		t.Fatal(err)
	}
	if err := crypto.VerifyPassword(hash, longest); err != nil {
		t.Errorf("right password: %v", err)
	}
	for name, password := range map[string]string{"other": "b", "empty": "", "longer": longest + "b"} {
		if err := crypto.VerifyPassword(hash, password); !errors.Is(err, crypto.ErrWrongPassword) {
			t.Errorf("%s password: %v, want ErrWrongPassword", name, err)
		}
	}
	if err := crypto.VerifyPassword("not a hash", "b"); err == nil || errors.Is(err, crypto.ErrWrongPassword) {
		t.Errorf("bad hash: %v, want another error than ErrWrongPassword", err)
	}
	if _, err := crypto.HashPassword(longest + "b"); !errors.Is(err, crypto.ErrPasswordTooLong) {
		t.Errorf("HashPassword = %v, want ErrPasswordTooLong", err)
	}
}

func TestSignature(t *testing.T) {
	t.Parallel()
	// Test case 2 of RFC 4231.
	const secret, message = config.Secret("Jefe"), "what do ya want for nothing?"
	const want = "5bdcc146bf60754e6a042426089575c75a003f089d2739839dec58b964ec3843"
	got, err := crypto.Sign(secret, []byte(message))
	if err != nil || got != want {
		t.Errorf("Sign = %s, %v; want %s", got, err, want)
	}
	if err := crypto.VerifySignature(secret, []byte(message), want); err != nil {
		t.Errorf("right signature: %v", err)
	}
	for name, err := range map[string]error{
		"other message": crypto.VerifySignature(secret, []byte("x"), want),
		"other secret":  crypto.VerifySignature("x", []byte(message), want),
		"cut":           crypto.VerifySignature(secret, []byte(message), want[:32]),
		"empty":         crypto.VerifySignature(secret, []byte(message), ""),
		"not hex":       crypto.VerifySignature(secret, []byte(message), "sha256="+want),
	} {
		if !errors.Is(err, crypto.ErrBadSignature) {
			t.Errorf("%s: %v, want ErrBadSignature", name, err)
		}
	}
	if _, err := crypto.Sign("", []byte(message)); !errors.Is(err, crypto.ErrNoSecret) {
		t.Errorf("Sign without a secret = %v, want ErrNoSecret", err)
	}
	if err := crypto.VerifySignature("", nil, ""); !errors.Is(err, crypto.ErrNoSecret) {
		t.Errorf("VerifySignature without a secret = %v, want ErrNoSecret", err)
	}
}
