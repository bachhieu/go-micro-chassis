// Command chassis is the developer tool of go-micro-chassis. It scaffolds
// parts of a service, checks its setup and documents its config. A service
// never needs it to build or to run.
//
//	go install github.com/bachhieu/go-micro-chassis/cmd/chassis@latest
//	chassis help
//
// It exits with 0 on success, 1 when the command failed and 2 when it was
// called with wrong arguments.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/bachhieu/go-micro-chassis/app/buildinfo"
)

// Exit codes.
const (
	exitOK     = 0
	exitFailed = 1
	exitUsage  = 2
)

const usage = `chassis is the developer tool of go-micro-chassis.

Usage:

  chassis <command> [arguments]

Commands:

  generate http-handler NAME   write an HTTP handler and its test
  generate consumer NAME       write a message handler and its test
  generate migration NAME      write the next SQL migration file
  config docs [PACKAGES]       print every config key of the packages (Markdown)
  doctor                       check the Go setup, the module and the config file
  completion bash              print the shell completion script
  version                      print the version of this tool
  help                         print this text

Run "chassis <command> -h" for the flags of a command.
`

// usageError is a call with wrong arguments.
type usageError struct{ msg string }

func (e usageError) Error() string { return e.msg }

func usagef(format string, args ...any) error {
	return usageError{msg: fmt.Sprintf(format, args...)}
}

// cli is where a command writes and how it runs other programs.
type cli struct {
	out, errOut io.Writer
	// run runs a program and returns its standard output.
	run func(ctx context.Context, name string, args ...string) ([]byte, error)
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	c := &cli{out: os.Stdout, errOut: os.Stderr, run: runProgram}
	code := c.main(ctx, os.Args[1:])
	stop()
	os.Exit(code)
}

// main runs the command in args and returns the exit code.
func (c *cli) main(ctx context.Context, args []string) int {
	err := c.dispatch(ctx, args)
	var wrongUse usageError
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
		return exitOK
	case errors.As(err, &wrongUse):
		fmt.Fprintf(c.errOut, "chassis: %v\nRun \"chassis help\" for usage.\n", err)
		return exitUsage
	default:
		fmt.Fprintf(c.errOut, "chassis: %v\n", err)
		return exitFailed
	}
}

func (c *cli) dispatch(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return usagef("no command given")
	}
	name, rest := args[0], args[1:]
	switch name {
	case "version", "config", "completion": // no flags of their own
		if len(rest) > 0 && isHelp(rest[0]) {
			name = "help"
		}
	}
	switch name {
	case "help", "-h", "-help", "--help":
		fmt.Fprint(c.out, usage)
		return nil
	case "version":
		return c.version(rest)
	case "generate":
		return c.generate(rest)
	case "config":
		if len(rest) == 0 || rest[0] != "docs" {
			return usagef("usage: chassis config docs [PACKAGES]")
		}
		return c.configDocs(ctx, rest[1:])
	case "doctor":
		return c.doctor(ctx, rest)
	case "completion":
		return c.completion(rest)
	default:
		return usagef("unknown command %q", name)
	}
}

func isHelp(arg string) bool { return arg == "-h" || arg == "-help" || arg == "--help" }

// parse parses the flags of a command, which may stand before or after its
// arguments, and returns the arguments.
func (c *cli) parse(fs *flag.FlagSet, args []string) ([]string, error) {
	fs.SetOutput(c.errOut)
	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil, err //nolint:wrapcheck // matched by main
			}
			return nil, usagef("%v", err)
		}
		if fs.NArg() == 0 {
			return positional, nil
		}
		positional = append(positional, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

func (c *cli) version(args []string) error {
	if len(args) > 0 {
		return usagef("version takes no argument")
	}
	b := buildinfo.Read()
	fmt.Fprintf(c.out, "chassis %s", toolVersion())
	if commit := b.ShortCommit(); commit != "" {
		fmt.Fprintf(c.out, " (%s)", commit)
	}
	fmt.Fprintf(c.out, " %s\n", b.GoVersion)
	return nil
}

// toolVersion is the version of this binary, "(devel)" for a local build.
func toolVersion() string {
	if v := buildinfo.Read().Version; v != "" {
		return v
	}
	return "(devel)"
}
