package app

import (
	"io"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// logo is printed at the top of the banner, one color per line.
var logo = [2]string{
	"█▀▀ █▀█ ▄▄ █▀▄▀█ █ █▀▀ █▀█ █▀█ ▄▄ █▀▀ █ █ ▄▀█ █▀ █▀ █ █▀",
	"█▄█ █▄█    █ ▀ █ █ █▄▄ █▀▄ █▄█    █▄▄ █▀█ █▀█ ▄█ ▄█ █ ▄█",
}

// ANSI styles used by the banner.
const (
	styleReset     = "\x1b[0m"
	styleBold      = "\x1b[1m"
	styleGray      = "\x1b[90m"
	styleRed       = "\x1b[31m"
	styleGreen     = "\x1b[32m"
	styleYellow    = "\x1b[33m"
	styleBlue      = "\x1b[94m"
	styleCyan      = "\x1b[36m"
	styleBoldWhite = "\x1b[1;97m"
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

// minBoxWidth is the minimum inner width of the banner box: the box is at
// least as wide as the logo (two border characters included).
var minBoxWidth = utf8.RuneCountInString(logo[0]) - 2

// text is a piece of banner text with an optional ANSI style. Widths are
// computed on the plain text, so styling never breaks the alignment.
type text struct {
	s     string
	style string
}

func (t text) width() int { return utf8.RuneCountInString(t.s) }

// line is a row of the banner made of styled pieces.
type line []text

func (l line) width() int {
	n := 0
	for _, t := range l {
		n += t.width()
	}
	return n
}

// render writes l, styled if color is set, padded with spaces to width.
func (l line) render(b *strings.Builder, color bool, width int) {
	for _, t := range l {
		if color && t.style != "" && t.s != "" {
			b.WriteString(t.style + t.s + styleReset)
		} else {
			b.WriteString(t.s)
		}
	}
	if pad := width - l.width(); pad > 0 {
		b.WriteString(strings.Repeat(" ", pad))
	}
}

// field is a label and value shown in the banner box.
type field struct {
	label string
	value line
}

func plain(s string) line { return line{{s, styleCyan}} }

// printBanner prints the start-up banner once every module is ready.
func (a *App) printBanner(runs []*moduleRun, startedIn time.Duration) {
	if !a.banner.shouldPrint() {
		return
	}
	_, _ = io.WriteString(a.banner.out, a.renderBanner(runs, a.Degraded(), startedIn, a.banner.useColor()))
}

// renderBanner builds the banner text:
//
//	█▀▀ █▀█ ▄▄ █▀▄▀█ █ █▀▀ █▀█ █▀█ ▄▄ █▀▀ █ █ ▄▀█ █▀ █▀ █ █▀
//	█▄█ █▄█    █ ▀ █ █ █▄▄ █▀▄ █▄█    █▄▄ █▀█ █▀█ ▄█ ▄█ █ ▄█
//
//	╭────────────── orders · 1.0.0 · dev ───────────────╮
//	│  Instance  05c3eb5de7230f10  Datacenter  local      │
//	│  PID       39728             GOMAXPROCS  20         │
//	│  Go        go1.26.4          Started in  1ms        │
//	│  Modules   db, worker, cache (optional)             │
//	╰─────────────────────────────────────────────────────╯
//	 ● Ready · Press Ctrl+C to stop
func (a *App) renderBanner(runs []*moduleRun, degraded []string, startedIn time.Duration, color bool) string {
	var b strings.Builder
	write := func(l line, width int) { l.render(&b, color, width) }

	// Logo.
	b.WriteString("\n")
	write(line{{"  " + logo[0], styleBlue}}, 0)
	b.WriteString("\n")
	write(line{{"  " + logo[1], styleCyan}}, 0)
	b.WriteString("\n\n")

	// Fields, two per row; empty values are left out.
	var fields []field
	add := func(label, value string) {
		if value != "" {
			fields = append(fields, field{label, plain(value)})
		}
	}
	add("Instance", a.cfg.InstanceID)
	add("Datacenter", a.cfg.Datacenter)
	add("Addr", a.cfg.Addr)
	add("PID", strconv.Itoa(os.Getpid()))
	add("GOMAXPROCS", strconv.Itoa(runtime.GOMAXPROCS(0)))
	add("Go", runtime.Version())
	add("Started in", startedIn.Round(time.Millisecond).String())

	var left, right []field
	for i, f := range fields {
		if i%2 == 0 {
			left = append(left, f)
		} else {
			right = append(right, f)
		}
	}
	labelW := func(fs []field) int {
		n := 0
		for _, f := range fs {
			n = max(n, utf8.RuneCountInString(f.label))
		}
		return n
	}
	valueW := func(fs []field) int {
		n := 0
		for _, f := range fs {
			n = max(n, f.value.width())
		}
		return n
	}
	modules := field{"Modules", moduleList(runs, degraded)}
	lw := max(labelW(left), utf8.RuneCountInString(modules.label))
	lv, rw, rv := valueW(left), labelW(right), valueW(right)

	rows := make([]line, 0, len(left)+1)
	for i, f := range left {
		row := line{{"  ", ""}, {pad(f.label, lw), styleGray}, {"  ", ""}}
		row = append(row, f.value...)
		if i < len(right) {
			row = append(row, text{strings.Repeat(" ", lv-f.value.width()) + "   ", ""},
				text{pad(right[i].label, rw), styleGray}, text{"  ", ""})
			row = append(row, right[i].value...)
		}
		rows = append(rows, row)
	}
	modRow := line{{"  ", ""}, {pad(modules.label, lw), styleGray}, {"  ", ""}}
	rows = append(rows, append(modRow, modules.value...))

	// Title on the top border.
	title := line{{" ", ""}}
	sep := false
	for _, s := range []string{a.cfg.Name, a.cfg.Version, a.cfg.Environment} {
		if s == "" {
			continue
		}
		if sep {
			title = append(title, text{" · ", styleGray})
		}
		title = append(title, text{s, styleBoldWhite})
		sep = true
	}
	title = append(title, text{" ", ""})

	inner := max(minBoxWidth, 2+lw+2+lv+3+rw+2+rv+2, title.width()+4)
	for _, r := range rows {
		inner = max(inner, r.width()+2)
	}

	// Center the title on the top border.
	fill := inner - title.width()
	write(line{{"  ╭" + strings.Repeat("─", fill/2), styleGray}}, 0)
	write(title, 0)
	write(line{{strings.Repeat("─", fill-fill/2) + "╮", styleGray}}, 0)
	b.WriteString("\n")
	for _, r := range rows {
		write(line{{"  │", styleGray}}, 0)
		write(r, inner)
		write(line{{"│", styleGray}}, 0)
		b.WriteString("\n")
	}
	write(line{{"  ╰" + strings.Repeat("─", inner) + "╯", styleGray}}, 0)
	b.WriteString("\n")
	write(line{{"   ● ", styleGreen}, {"Ready", styleBold + styleGreen}, {" · Press Ctrl+C to stop", styleGray}}, 0)
	b.WriteString("\n\n")
	return b.String()
}

// pad right-pads s with spaces to n runes.
func pad(s string, n int) string {
	if w := utf8.RuneCountInString(s); w < n {
		return s + strings.Repeat(" ", n-w)
	}
	return s
}

// moduleList lists module names in registration order, marking optional and
// degraded ones.
func moduleList(runs []*moduleRun, degraded []string) line {
	if len(runs) == 0 {
		return plain("none")
	}
	var l line
	for i, r := range runs {
		if i > 0 {
			l = append(l, text{", ", styleGray})
		}
		l = append(l, text{r.name, styleCyan})
		switch {
		case slices.Contains(degraded, r.name):
			l = append(l, text{" (degraded)", styleRed})
		case r.optional:
			l = append(l, text{" (optional)", styleYellow})
		}
	}
	return l
}
