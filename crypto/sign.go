package crypto

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"

	"github.com/bachhieu/go-micro-chassis/config"
)

// Errors of Sign and VerifySignature.
var (
	// ErrNoSecret means the secret is empty, so that anyone could sign.
	ErrNoSecret = errors.New("crypto: no secret to sign with")
	// ErrBadSignature means the message was signed with another secret, or was
	// changed since.
	ErrBadSignature = errors.New("crypto: bad signature")
)

// Sign returns the HMAC-SHA256 of message in hex, as webhooks send it. Put the
// time into the message, so that the receiver can refuse an old one sent again.
func Sign(secret config.Secret, message []byte) (string, error) {
	mac, err := sum(secret, message)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(mac), nil
}

// VerifySignature returns nil when signature is the one Sign makes, and
// ErrBadSignature when it is not. message is the body as it was received, before
// any decoding. Remove a prefix such as "sha256=" from signature first.
func VerifySignature(secret config.Secret, message []byte, signature string) error {
	want, err := sum(secret, message)
	if err != nil {
		return err
	}
	got, err := hex.DecodeString(signature)
	if err != nil || !hmac.Equal(got, want) {
		return ErrBadSignature
	}
	return nil
}

func sum(secret config.Secret, message []byte) ([]byte, error) {
	if secret == "" {
		return nil, ErrNoSecret
	}
	mac := hmac.New(sha256.New, []byte(secret.Reveal()))
	mac.Write(message)
	return mac.Sum(nil), nil
}
