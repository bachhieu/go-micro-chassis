// Package banner renders the start-up banner of an App.
package banner

import (
	"cmp"
	"math"
	"net"
	"os"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bachhieu/go-micro-chassis/platform"
)

// logo is printed at the top of the banner. In letters of this size the full
// name, go-micro-chassis, does not fit in 80 columns.
var logo = [5]string{
	" ██████  ██   ██   █████   ███████  ███████  ██  ███████",
	"██       ██   ██  ██   ██  ██       ██       ██  ██     ",
	"██       ███████  ███████  ███████  ███████  ██  ███████",
	"██       ██   ██  ██   ██       ██       ██  ██       ██",
	" ██████  ██   ██  ██   ██  ███████  ███████  ██  ███████",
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
	Addr     string // the listen address of a transport, else ""
	Optional bool
	Degraded bool
}

// Info is what the banner shows. Empty values are left out.
type Info struct {
	Name, Version, Environment string
	InstanceID, Datacenter     string
	Hostname, Node             string
	PodName, PodIP             string
	GoVersion, Chassis, Commit string
	CommitTime                 time.Time
	Modules                    []Module
	StartedIn                  time.Duration
}

// Print writes the banner to stdout if it is a terminal. Anywhere else it
// would break up the logs.
func Print(info Info) {
	if platform.IsTerminal(os.Stdout) {
		_, _ = os.Stdout.WriteString(Render(info, platform.HasColor(os.Stdout)))
	}
}

// minBoxWidth is the minimum inner width of the banner box.
const minBoxWidth = 55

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

// row is a line of the box: one field, or two side by side.
type row struct {
	left, right field // no right field: its label is ""
}

// section is a group of rows. Its title is on the line above it.
type section struct {
	title string // "" for the first one, under the name of the service
	rows  []row
}

// Render builds the banner text:
//
//	 ██████  ██   ██   █████   ███████  ███████  ██  ███████
//	██       ██   ██  ██   ██  ██       ██       ██  ██
//	██       ███████  ███████  ███████  ███████  ██  ███████
//	██       ██   ██  ██   ██       ██       ██  ██       ██
//	 ██████  ██   ██  ██   ██  ███████  ███████  ██  ███████
//
//	╭──────────────────── orders · 1.0.0 ────────────────────╮
//	│  PID         39728              GOMAXPROCS  20         │
//	│  GOMEMLIMIT  450MiB             Go          go1.26.12  │
//	├─ Instance ─────────────────────────────────────────────┤
//	│  ID          05c3eb5de7230f10   Env         dev        │
//	├─ Modules ──────────────────────────────────────────────┤
//	│  database    ● sqldb   ● redb (optional)               │
//	│  worker      ● emails                                  │
//	├─ Transports ───────────────────────────────────────────┤
//	│  http-admin  ● 127.0.0.1:8091                          │
//	│  http-main   ● :8090                                   │
//	╰────────────────────────────────────────────────────────╯
//	 ● Ready in 12ms · Press Ctrl+C to stop
func Render(info Info, color bool) string {
	var b strings.Builder
	write := func(l line) { l.render(&b, color, 0); b.WriteString("\n") }

	b.WriteString("\n")
	for i, l := range logo {
		style := styleBlue
		if i >= len(logo)/2 {
			style = styleCyan
		}
		write(line{{"  " + l, style}})
	}
	b.WriteString("\n")
	renderBox(&b, color, titleLine(info), []section{
		{"", runtimeRows(info)},
		{"Instance", instanceRows(info)},
		{"Modules", moduleRows(info.Modules)},
		{"Transports", transportRows(info.Modules)},
	})
	write(line{
		{"   ● ", styleGreen},
		{"Ready", styleBold + styleGreen},
		{" in ", styleGray},
		{info.StartedIn.Round(time.Millisecond).String(), styleBoldWhite},
		{" · Press Ctrl+C to stop", styleGray},
	})
	b.WriteString("\n")
	return b.String()
}

// renderBox writes the sections in a box with title centered on its top
// border. Empty sections are left out.
func renderBox(b *strings.Builder, color bool, title line, sections []section) {
	sections = slices.DeleteFunc(sections, func(s section) bool { return len(s.rows) == 0 })
	lines := layout(sections)
	inner := max(minBoxWidth, title.width()+4)
	for _, section := range lines {
		for _, l := range section {
			inner = max(inner, l.width()+2)
		}
	}
	border := func(s string) { line{{s, styleGray}}.render(b, color, 0) }

	fill := inner - title.width()
	border("  ╭" + strings.Repeat("─", fill/2))
	title.render(b, color, 0)
	border(strings.Repeat("─", fill-fill/2) + "╮")
	b.WriteString("\n")
	for i, s := range sections {
		if s.title != "" {
			name := text{" " + s.title + " ", styleBold + styleBlue}
			border("  ├─")
			line{name}.render(b, color, 0)
			border(strings.Repeat("─", inner-1-name.width()) + "┤")
			b.WriteString("\n")
		}
		for _, l := range lines[i] {
			border("  │")
			l.render(b, color, inner)
			border("│")
			b.WriteString("\n")
		}
	}
	border("  ╰" + strings.Repeat("─", inner) + "╯")
	b.WriteString("\n")
}

// layout aligns the labels and values of every section in the same columns.
func layout(sections []section) [][]line {
	var leftLabel, leftValue, rightLabel int
	for _, s := range sections {
		for _, r := range s.rows {
			leftLabel = max(leftLabel, utf8.RuneCountInString(r.left.label))
			if r.right.label != "" {
				leftValue = max(leftValue, r.left.value.width())
				rightLabel = max(rightLabel, utf8.RuneCountInString(r.right.label))
			}
		}
	}

	out := make([][]line, len(sections))
	for i, s := range sections {
		for _, r := range s.rows {
			l := line{{"  " + pad(r.left.label, leftLabel) + "  ", styleGray}}
			l = append(l, r.left.value...)
			if r.right.label != "" {
				gap := strings.Repeat(" ", leftValue-r.left.value.width()+3)
				l = append(l, text{gap + pad(r.right.label, rightLabel) + "  ", styleGray})
				l = append(l, r.right.value...)
			}
			out[i] = append(out[i], l)
		}
	}
	return out
}

// titleLine is the name and version of the service.
func titleLine(info Info) line {
	title := line{{" ", ""}}
	for _, s := range []string{info.Name, shortVersion(info.Version)} {
		if s == "" {
			continue
		}
		if len(title) > 1 {
			title = append(title, text{" · ", styleGray})
		}
		title = append(title, text{s, styleBoldWhite})
	}
	return append(title, text{" ", ""})
}

// instanceRows is where this instance runs.
func instanceRows(info Info) []row {
	return pairs([]field{
		{"ID", plain(info.InstanceID)},
		{"Mode", plain(info.Environment)},
		{"Datacenter", plain(info.Datacenter)},
		{"Host", plain(info.Hostname)},
		{"Node", plain(info.Node)},
		{"Pod", plain(info.PodName)},
		{"Pod IP", plain(info.PodIP)},
	})
}

// runtimeRows is the process and the build.
func runtimeRows(info Info) []row {
	committed := ""
	if !info.CommitTime.IsZero() {
		committed = info.CommitTime.Format(time.DateTime)
	}
	return pairs([]field{
		{"PID", plain(strconv.Itoa(os.Getpid()))},
		{"Go", plain(info.GoVersion)},
		{"GOMAXPROCS", plain(strconv.Itoa(runtime.GOMAXPROCS(0)))},
		{"GOMEMLIMIT", plain(memoryLimit(debug.SetMemoryLimit(-1)))}, // a negative limit only reads it
		{"Chassis", plain(shortVersion(info.Chassis))},
		{"Commit", plain(info.Commit)},
		{"Committed", plain(committed)},
	})
}

// maxVersionWidth keeps the box within a terminal of 80 columns.
const maxVersionWidth = 22

// shortVersion cuts a long version, such as the pseudo-version of an untagged
// build; the banner shows its commit in another field.
func shortVersion(v string) string {
	if r := []rune(v); len(r) > maxVersionWidth {
		return string(r[:maxVersionWidth-1]) + "…"
	}
	return v
}

// pairs puts fields two per row, without the empty ones.
func pairs(fields []field) []row {
	fields = slices.DeleteFunc(fields, func(f field) bool { return f.value.width() == 0 })
	var rows []row
	for pair := range slices.Chunk(fields, 2) {
		r := row{left: pair[0]}
		if len(pair) == 2 {
			r.right = pair[1]
		}
		rows = append(rows, r)
	}
	return rows
}

// transportRows returns a row per transport with its address.
func transportRows(modules []Module) []row {
	var rows []row
	for _, m := range modules {
		if m.Addr == "" {
			continue
		}
		host, port := splitAddr(m.Addr)
		value := line{bullet(m), {host, styleGray}, {":" + port, styleBoldWhite}}
		rows = append(rows, row{left: field{m.Name, append(value, mark(m)...)}})
	}
	return rows
}

// splitAddr splits a listen address. The host is "" when it means every
// interface.
func splitAddr(addr string) (host, port string) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", addr
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
		return "", port
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return host, port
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

// moduleRows returns a row per category, in the order of their first module,
// without the transports.
func moduleRows(modules []Module) []row {
	var order []string
	byCategory := map[string]line{}
	for _, m := range modules {
		if m.Addr != "" {
			continue
		}
		c := cmp.Or(m.Category, "other")
		l := byCategory[c]
		if l == nil {
			order = append(order, c)
		} else {
			l = append(l, text{"   ", ""})
		}
		l = append(l, bullet(m), text{m.Name, styleCyan})
		byCategory[c] = append(l, mark(m)...)
	}
	rows := make([]row, len(order))
	for i, c := range order {
		rows[i] = row{left: field{c, byCategory[c]}}
	}
	return rows
}

// bullet is green, or red for a degraded module.
func bullet(m Module) text {
	if m.Degraded {
		return text{"● ", styleRed}
	}
	return text{"● ", styleGreen}
}

// mark tells an optional or a degraded module.
func mark(m Module) line {
	switch {
	case m.Degraded:
		return line{{" (degraded)", styleRed}}
	case m.Optional:
		return line{{" (optional)", styleYellow}}
	default:
		return nil
	}
}
