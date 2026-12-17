// Command examples encrypts a value, changes the key, then signs a webhook and
// checks a password:
//
//	go run ./crypto/examples
package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"os"

	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/crypto"
	"github.com/bachhieu/go-micro-chassis/logger"
)

func main() {
	ctx := context.Background()
	if err := run(ctx); err != nil {
		logger.Error(ctx, "example failed", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	// A service calls crypto.Load() instead: its keys are in the config.
	cfg := crypto.Config{ActiveKey: "k1", Keys: map[string]config.Secret{"k1": newKey()}}
	keys, err := crypto.New(cfg)
	if err != nil {
		return err
	}
	stored := keys.Encrypt([]byte("0912345678"))
	logger.Info(ctx, "encrypted", "stored", stored)

	cfg.ActiveKey, cfg.Keys["k2"] = "k2", newKey()
	if keys, err = crypto.New(cfg); err != nil {
		return err
	}
	phone, err := keys.Decrypt(stored)
	if err != nil {
		return err
	}
	logger.Info(ctx, "decrypted with the old key", "phone", string(phone), "needs_rotation", keys.NeedsRotation(stored))

	body := []byte(`{"order":42}`)
	signature, err := crypto.Sign("webhook-secret", body)
	if err != nil {
		return err
	}
	logger.Info(ctx, "signed", "signature", signature, "err", crypto.VerifySignature("webhook-secret", body, signature))

	hash, err := crypto.HashPassword("correct horse")
	if err != nil {
		return err
	}
	logger.Info(ctx, "wrong password", "err", crypto.VerifyPassword(hash, "battery staple"))
	return nil
}

func newKey() config.Secret {
	key := make([]byte, 32)
	_, _ = rand.Read(key) // never fails
	return config.Secret(base64.StdEncoding.EncodeToString(key))
}
