package app

import (
	"context"
	"errors"
	"flag"
	"io/fs"
	"os"
	"sync"

	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// configPath is the --config flag: the config file New loads.
var configPath = flag.String("config", "config.yaml", "path of the config file")

// bootstrapOnce guards the config and logger setup done by New.
var bootstrapOnce sync.Once

// bootstrap loads the config and configures the logger, once, unless the
// config is already initialized. It returns the function that closes the log
// file to the first caller only.
func bootstrap() (closeLog func()) {
	bootstrapOnce.Do(func() {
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
		closeLog = logger.MustInit()
		if file == "" {
			logger.Default().Info(context.Background(), "no config file, running on defaults", "path", *configPath)
		}
	})
	return closeLog
}

// configFile returns the config file New loads: the --config flag when set,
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

// closeLogFile flushes and closes the log file opened by New, once, when
// Run returns. A record logged later to the file reopens it.
func (a *App) closeLogFile() {
	if a.closeLog != nil {
		a.closeLogOnce.Do(a.closeLog)
	}
}
