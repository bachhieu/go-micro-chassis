// Package platform tells what the process runs on: the operating system, the
// memory limit of its container, and whether its output is a terminal that
// shows colors.
package platform

import (
	"os"
	"runtime"
)

// IsWindows reports whether the process runs on Windows.
func IsWindows() bool { return runtime.GOOS == "windows" }

// IsMac reports whether the process runs on macOS.
func IsMac() bool { return runtime.GOOS == "darwin" }

// IsTerminal reports whether f is a terminal, not a file or a pipe.
func IsTerminal(f *os.File) bool {
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// HasColor reports whether f is a terminal that shows ANSI colors. It is
// false when NO_COLOR is set (https://no-color.org) or TERM is "dumb". On
// Windows it turns ANSI codes on: an old console prints them as text otherwise.
func HasColor(f *os.File) bool {
	if _, ok := os.LookupEnv("NO_COLOR"); ok || os.Getenv("TERM") == "dumb" || !IsTerminal(f) {
		return false
	}
	return !IsWindows() || enableANSI(f)
}
