// Package bootstrap sets up the process once: the memory limit of the Go
// runtime and the logger.
package bootstrap

import (
	"context"
	"sync"

	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger"
	"github.com/bachhieu/go-micro-chassis/platform"
)

// once guards the setup done by Run.
var once sync.Once

// Run sets the memory limit, then configures the logger from the config, unless
// a test replaced the config. It does this once.
func Run() {
	once.Do(func() {
		setMemoryLimit(platform.ContainerMemoryLimit())
		file, auto := config.AutoLoaded()
		if !auto {
			return
		}
		logger.MustInit()
		if file == "" {
			logger.Info(context.Background(), "no config file, running on defaults")
		}
	})
}
