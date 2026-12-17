package crypto

import (
	"errors"
	"fmt"

	"golang.org/x/crypto/bcrypt"
)

// passwordCost makes one hash take about a quarter of a second, which is what
// slows down whoever stole the hashes.
const passwordCost = 12

// MaxPasswordBytes is the longest password bcrypt takes. A letter with a
// diacritic takes 2 or 3 bytes.
const MaxPasswordBytes = 72

// Errors of HashPassword and VerifyPassword.
var (
	// ErrPasswordTooLong means the password is longer than MaxPasswordBytes.
	ErrPasswordTooLong = fmt.Errorf("crypto: password is longer than %d bytes", MaxPasswordBytes)
	// ErrWrongPassword means the password is not the one that was hashed.
	ErrWrongPassword = errors.New("crypto: wrong password")
)

// HashPassword returns the bcrypt hash of password, to store. It holds its own
// salt. It takes about a quarter of a second of CPU: limit how often a caller
// may try to log in.
func HashPassword(password string) (string, error) {
	if len(password) > MaxPasswordBytes {
		return "", ErrPasswordTooLong
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), passwordCost)
	if err != nil {
		return "", fmt.Errorf("crypto: hash password: %w", err)
	}
	return string(hash), nil
}

// VerifyPassword returns nil when password is the one hash was made from, and
// ErrWrongPassword when it is not. Any other error means that hash is not a
// bcrypt hash.
func VerifyPassword(hash, password string) error {
	if len(password) > MaxPasswordBytes { // bcrypt would compare the first 72 bytes only
		return ErrWrongPassword
	}
	err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password))
	if errors.Is(err, bcrypt.ErrMismatchedHashAndPassword) {
		return ErrWrongPassword
	}
	if err != nil {
		return fmt.Errorf("crypto: verify password: %w", err)
	}
	return nil
}
