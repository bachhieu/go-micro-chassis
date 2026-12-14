package app

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/core/metadata"
)

// configInfo reads the metadata section of the package config instance.
func configInfo() (metadata.Info, error) {
	var info metadata.Info
	err := config.UnmarshalKey(metadata.DefaultSection, &info)
	return info, err
}

// resolveInfo builds the instance metadata. Earlier sources win:
//
//  1. options (WithName, WithVersion), given as opt;
//  2. the "app" config section, if config is initialized;
//  3. Kubernetes Downward API environment variables (metadata.FromEnv);
//  4. the OS host name, and for InstanceID the pod name or else a random ID.
//
// A config section that cannot be read is an error: Run reports it.
func resolveInfo(
	opt metadata.Info,
	fromConfig func() (metadata.Info, error),
	getenv func(string) string,
	hostname func() (string, error),
) (metadata.Info, error) {
	cfg, err := fromConfig()
	if err != nil && !errors.Is(err, config.ErrNotInitialized) {
		err = fmt.Errorf("metadata: %w", err)
	} else {
		err = nil
	}

	info := opt.Merge(cfg).Merge(metadata.FromEnv(getenv))
	if info.Hostname == "" {
		info.Hostname, _ = hostname() // best effort: empty if unknown
	}
	if info.InstanceID == "" {
		info.InstanceID = info.PodName
	}
	if info.InstanceID == "" {
		info.InstanceID = randomID()
	}
	return info, err
}

// randomID returns 16 random hex characters.
func randomID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b) // never fails since Go 1.24
	return hex.EncodeToString(b)
}
