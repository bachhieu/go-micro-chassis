// Package banner renders the start-up banner of an App.
package banner

import (
	"cmp"
	"math"
	"os"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bachhieu/go-micro-chassis/internal/platform"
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

// Module is a registered module as the banner shows it.
type Module struct {
	Name     string
	Category string // "" is shown as "other"
	Optional bool
	Degraded bool
}

// Info is what the banner shows. Empty values are left out.
type Info struct {
	Name, Version, Environment   string
	InstanceID, Datacenter, Addr string
	Hostname, Node               string
	PodName, PodIP               string
	GoVersion, Chassis, Commit   string
	CommitTime                   time.Time
	Modules                      []Module
	StartedIn                    time.Duration
}

// Print writes the banner to stdout if it is a terminal. Anywhere else it
// would break up the logs.
func Print(info Info) {
	if platform.IsTerminal(os.Stdout) {
		_, _ = os.Stdout.WriteString(Render(info, platform.HasColor(os.Stdout)))
	}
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

// Render builds the banner text:
//
//	█▀▀ █▀█ ▄▄ █▀▄▀█ █ █▀▀ █▀█ █▀█ ▄▄ █▀▀ █ █ ▄▀█ █▀ █▀ █ █▀
//	█▄█ █▄█    █ ▀ █ █ █▄▄ █▀▄ █▄█    █▄▄ █▀█ █▀█ ▄█ ▄█ █ ▄█
//
//	╭───────────────── orders · 1.0.0 · dev ─────────────────╮
//	│  Instance    05c3eb5de7230f10   Datacenter  local      │
//	│  PID         39728              GOMAXPROCS  20         │
//	│  GOMEMLIMIT  450MiB             Go          go1.26.12  │
//	│  Commit      2284c25e1f0a       Started in  1ms        │
//	│  database    sqldb, redb (optional)                    │
//	│  worker      emails                                    │
//	╰────────────────────────────────────────────────────────╯
//	 ● Ready · Press Ctrl+C to stop
func Render(info Info, color bool) string {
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
	add("Instance", info.InstanceID)
	add("Datacenter", info.Datacenter)
	add("Addr", info.Addr)
	add("Host", info.Hostname)
	add("Node", info.Node)
	add("Pod", info.PodName)
	add("Pod IP", info.PodIP)
	add("PID", strconv.Itoa(os.Getpid()))
	add("GOMAXPROCS", strconv.Itoa(runtime.GOMAXPROCS(0)))
	add("GOMEMLIMIT", memoryLimit(debug.SetMemoryLimit(-1))) // a negative limit only reads it
	add("Go", info.GoVersion)
	add("Chassis", info.Chassis)
	add("Commit", info.Commit)
	if !info.CommitTime.IsZero() {
		add("Committed", info.CommitTime.Format(time.DateTime))
	}
	add("Started in", info.StartedIn.Round(time.Millisecond).String())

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
	modules := moduleFields(info.Modules)
	lw := max(labelW(left), labelW(modules))
	lv, rw, rv := valueW(left), labelW(right), valueW(right)

	rows := make([]line, 0, len(left)+len(modules))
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
	for _, f := range modules {
		row := line{{"  ", ""}, {pad(f.label, lw), styleGray}, {"  ", ""}}
		rows = append(rows, append(row, f.value...))
	}

	// Title on the top border.
	title := line{{" ", ""}}
	sep := false
	for _, s := range []string{info.Name, info.Version, info.Environment} {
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

// memoryLimit formats the soft memory limit of the Go runtime in MiB, or
// "none" when it has no limit.
func memoryLimit(bytes int64) string {
	if bytes == math.MaxInt64 {
		return "none"
	}
	mib := math.Round(float64(bytes)/(1<<20)*10) / 10
	return strconv.FormatFloat(mib, 'f', -1, 64) + "MiB"
}

// pad right-pads s with spaces to n runes.
func pad(s string, n int) string {
	if w := utf8.RuneCountInString(s); w < n {
		return s + strings.Repeat(" ", n-w)
	}
	return s
}

// moduleFields returns a field per category, in the order of their first
// module.
func moduleFields(modules []Module) []field {
	if len(modules) == 0 {
		return []field{{"Modules", plain("none")}}
	}
	var order []string
	byCategory := map[string][]Module{}
	for _, m := range modules {
		c := cmp.Or(m.Category, "other")
		if byCategory[c] == nil {
			order = append(order, c)
		}
		byCategory[c] = append(byCategory[c], m)
	}
	fields := make([]field, len(order))
	for i, c := range order {
		fields[i] = field{c, moduleList(byCategory[c])}
	}
	return fields
}

// moduleList lists module names in registration order, marking optional and
// degraded ones.
func moduleList(modules []Module) line {
	var l line
	for i, m := range modules {
		if i > 0 {
			l = append(l, text{", ", styleGray})
		}
		l = append(l, text{m.Name, styleCyan})
		switch {
		case m.Degraded:
			l = append(l, text{" (degraded)", styleRed})
		case m.Optional:
			l = append(l, text{" (optional)", styleYellow})
		}
	}
	return l
}
