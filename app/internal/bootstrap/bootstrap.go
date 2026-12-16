// Package bootstrap sets up the process once: the memory limit of the Go
// runtime, the config file given by --config, and the logger.
package bootstrap

import (
	"context"
	"errors"
	"flag"
	"io/fs"
	"os"
	"sync"

	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/internal/platform"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// configPath is the --config flag: the config file Run loads.
var configPath = flag.String("config", "config.yaml", "path of the config file")

// once guards the setup done by Run.
var once sync.Once

// Run sets the memory limit, then loads the config and configures the logger
// unless the config is already initialized. It does this once.
func Run() {
	once.Do(func() {
		setMemoryLimit(platform.ContainerMemoryLimit())
		if config.Cfg() != nil {
			return
		}
		flag.Parse()
		file := configFile()
		if file != "" {
			config.MustInit(config.WithFile(file))
		} else {
			config.MustInit()
		}
		logger.MustInit()
		if file == "" {
			logger.Info(context.Background(), "no config file, running on defaults", "path", *configPath)
		}
	})
}

// configFile returns the config file Run loads: the --config flag when set,
// else config.yaml when it exists, else "" for the defaults.
func configFile() string {
	set := false
	flag.Visit(func(f *flag.Flag) { set = set || f.Name == "config" })
	if !set {
		if _, err := os.Stat(*configPath); errors.Is(err, fs.ErrNotExist) {
			return ""
		}
	}
	return *configPath
}
