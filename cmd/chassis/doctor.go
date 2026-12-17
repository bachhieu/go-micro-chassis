package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"strings"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/app/buildinfo"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// errUnhealthy is returned by doctor when a check failed; the report says
// which one.
var errUnhealthy = errors.New("doctor found problems")

// status is the result of a check.
type status string

const (
	statusOK   status = "ok"
	statusWarn status = "warn" // works, or is needed only for some tasks
	statusFail status = "fail"
)

// doctor checks what a service needs to build and start, and prints one line
// per check.
func (c *cli) doctor(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("chassis doctor", flag.ContinueOnError)
	file := flags.String("config", "config.yaml", "config file of the service")
	rest, err := c.parse(flags, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef("doctor takes no argument")
	}

	fileSet := false
	flags.Visit(func(f *flag.Flag) { fileSet = fileSet || f.Name == "config" })

	failed := false
	for _, check := range []struct {
		name string
		run  func() (status, string)
	}{
		{"go", func() (status, string) { return c.checkGo(ctx) }},
		{"module", func() (status, string) { return c.checkModule(ctx) }},
		{"config", func() (status, string) { return checkConfig(*file, fileSet) }}, //nolint:contextcheck // loading a file takes no context
		{"docker", func() (status, string) { return c.checkDocker(ctx) }},
	} {
		st, detail := check.run()
		failed = failed || st == statusFail
		fmt.Fprintf(c.out, "%-4s  %-6s  %s\n", st, check.name, detail)
	}
	if failed {
		return errUnhealthy
	}
	return nil
}

func (c *cli) checkGo(ctx context.Context) (status, string) {
	out, err := c.run(ctx, "go", "env", "GOVERSION")
	if err != nil {
		return statusFail, err.Error()
	}
	return statusOK, string(bytes.TrimSpace(out))
}

// checkModule checks that the current module is the chassis or requires it.
func (c *cli) checkModule(ctx context.Context) (status, string) {
	out, err := c.run(ctx, "go", "list", "-m", "-json", buildinfo.ChassisModule)
	if err != nil {
		return statusFail, "the current module does not require " + buildinfo.ChassisModule + ": " + err.Error()
	}
	var m struct {
		Version string
		Dir     string
		Main    bool
		Replace *struct{ Path, Version string }
	}
	if err := json.Unmarshal(out, &m); err != nil {
		return statusFail, "read go list: " + err.Error()
	}
	switch {
	case m.Main:
		return statusOK, "chassis from the local checkout " + m.Dir
	case m.Replace != nil:
		return statusWarn, fmt.Sprintf("chassis %s is replaced by %s: do not release this", m.Version, m.Replace.Path)
	default:
		return statusOK, "chassis " + m.Version
	}
}

// checkConfig loads file as the service does, secret references included, and
// validates the sections every service has. The other ones belong to modules
// this tool does not know. As for a service, only a file that was asked for
// must exist.
func checkConfig(file string, required bool) (status, string) {
	if _, err := os.Stat(file); errors.Is(err, fs.ErrNotExist) && !required {
		return statusWarn, file + " not found: every module uses its defaults"
	}
	cfg, err := config.New(config.WithFile(file), config.WithAllowUnknownKeys())
	if err != nil {
		return statusFail, err.Error()
	}
	appCfg, logCfg := app.DefaultConfig(), logger.DefaultConfig()
	if err := errors.Join(
		cfg.UnmarshalKey(app.ConfigSection, &appCfg),
		cfg.UnmarshalKey(logger.DefaultSection, &logCfg),
	); err != nil {
		return statusFail, strings.ReplaceAll(err.Error(), "\n", "; ")
	}
	if appCfg.Name == "" {
		return statusWarn, file + " loads, but app.name is empty: set it, or use app.WithName"
	}
	return statusOK, file + " loads (sections app and log are valid)"
}

func (c *cli) checkDocker(ctx context.Context) (status, string) {
	out, err := c.run(ctx, "docker", "version", "--format", "{{.Server.Version}}")
	if err != nil {
		return statusWarn, "not available, needed only for local databases and integration tests"
	}
	return statusOK, string(bytes.TrimSpace(out))
}

// runProgram runs a program; its error holds what the program printed.
func runProgram(ctx context.Context, name string, args ...string) ([]byte, error) {
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // fixed programs: go and docker
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return nil, fmt.Errorf("%s %s: %w: %s", name, args[0], err, msg)
		}
		return nil, fmt.Errorf("%s %s: %w", name, args[0], err)
	}
	return out, nil
}
