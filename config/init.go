package config

import (
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
)

// configPath is the --config flag: the file loaded by the first read.
var configPath = flag.String("config", "config.yaml", "path of the config file")

// AutoLoaded reports whether a read loaded the package config instance, rather
// than ReplaceCfg, and from which file: "" when there was none.
func AutoLoaded() (file string, ok bool) {
	c := Cfg()
	return c.autoFile, c.auto
}

// instance returns the package config instance and loads it on the first read.
//
//nolint:contextcheck // loading is not bound to the context of the first reader
func instance() (*Config, error) {
	cfgMu.RLock()
	c := cfg
	cfgMu.RUnlock()
	if c != nil {
		return c, nil
	}

	cfgMu.Lock()
	defer cfgMu.Unlock()
	if cfg != nil { // another read loaded it
		return cfg, nil
	}
	opts := []Option{withProcessEnv()}
	file := configFile()
	if file != "" {
		opts = append(opts, WithFile(file))
	}
	c, err := newInstance(opts...)
	if err != nil {
		return nil, err
	}
	c.auto, c.autoFile = true, file
	cfg = c
	return c, nil
}

func newInstance(opts ...Option) (*Config, error) {
	c, err := New(opts...)
	if err != nil {
		return nil, fmt.Errorf("load the config of the process: %w", err)
	}
	c.allowUnknown = true // allow unknown keys in the config file, for forward compatibility
	return c, nil
}

// configFile returns the --config flag when set, else config.yaml when it
// exists, else "".
func configFile() string {
	if !flag.Parsed() {
		flag.Parse()
	}
	set := false
	flag.Visit(func(f *flag.Flag) { set = set || f.Name == "config" })
	if !set {
		if _, err := os.Stat(*configPath); errors.Is(err, fs.ErrNotExist) {
			return ""
		}
	}
	return *configPath
}
