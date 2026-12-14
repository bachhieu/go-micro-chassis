package app

import (
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"
)

// logo is printed at the top of the banner.
const logo = `  ┌─┐┬ ┬┌─┐┌─┐┌─┐┬┌─┐
  │  ├─┤├─┤└─┐└─┐│└─┐
  └─┘┴ ┴┴ ┴└─┘└─┘┴└─┘  go-micro-chassis`

// ANSI colors used by the banner.
const (
	colorReset = "\x1b[0m"
	colorBlue  = "\x1b[34m"
	colorCyan  = "\x1b[36m"
	colorGreen = "\x1b[32m"
)

// bannerConfig says whether and where the banner is printed.
type bannerConfig struct {
	enabled *bool // nil: only when out is a terminal
	out     io.Writer
	color   *bool // nil: when out is a terminal and NO_COLOR is unset
}

func (b bannerConfig) shouldPrint() bool {
	if b.enabled != nil {
		return *b.enabled
	}
	return isCharDevice(b.out)
}

func (b bannerConfig) useColor() bool {
	if b.color != nil {
		return *b.color
	}
	if _, ok := os.LookupEnv("NO_COLOR"); ok {
		return false
	}
	return isCharDevice(b.out)
}

// isCharDevice reports whether w is a character device such as a terminal.
func isCharDevice(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// printBanner prints the start-up banner once every module is ready.
func (a *App) printBanner(runs []*moduleRun, startedIn time.Duration) {
	if !a.banner.shouldPrint() {
		return
	}
	color := a.banner.useColor()
	paint := func(c, s string) string {
		if !color {
			return s
		}
		return c + s + colorReset
	}
	var b strings.Builder
	line := func(label, value string) {
		if value == "" {
			return
		}
		fmt.Fprintf(&b, "  %s %s\n", (label + " " + strings.Repeat(".", 12))[:13], paint(colorCyan, value))
	}

	b.WriteString("\n")
	b.WriteString(paint(colorBlue, logo))
	b.WriteString("\n\n")
	line("Service", a.info.Name)
	line("Version", a.info.Version)
	line("Environment", a.info.Environment)
	line("Datacenter", a.info.Datacenter)
	line("Instance", a.info.InstanceID)
	line("PID", fmt.Sprint(os.Getpid()))
	line("GOMAXPROCS", fmt.Sprint(runtime.GOMAXPROCS(0)))
	line("Go", runtime.Version())
	line("Modules", moduleList(runs, a.Degraded()))
	line("Started in", startedIn.Round(time.Millisecond).String())
	b.WriteString("\n  ")
	b.WriteString(paint(colorGreen, "Ready. Press Ctrl+C to stop."))
	b.WriteString("\n\n")

	_, _ = io.WriteString(a.banner.out, b.String()) // best effort
}

// moduleList lists module names, marking optional and degraded ones.
func moduleList(runs []*moduleRun, degraded []string) string {
	names := make([]string, 0, len(runs))
	for _, r := range runs {
		name := r.name
		switch {
		case slices.Contains(degraded, r.name):
			name += " (degraded)"
		case r.optional:
			name += " (optional)"
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}
