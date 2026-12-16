package banner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestRenderBannerBoxIsAligned(t *testing.T) {
	t.Parallel()

	modules := func(degraded string, names ...string) []Module {
		out := make([]Module, len(names))
		for i, n := range names {
			out[i] = Module{Name: n, Optional: strings.HasPrefix(n, "opt-"), Degraded: n == degraded}
		}
		return out
	}
	tests := map[string]struct {
		info Info
		want []string
	}{
		"full": {
			info: Info{Name: "orders", Version: "1.0.0", Environment: "dev", Datacenter: "hn1", Addr: ":8080", InstanceID: "abc",
				Modules: modules("", "db", "opt-cache")},
			want: []string{"orders · 1.0.0 · dev", "Datacenter", "hn1", "Addr", ":8080", "db, opt-cache (optional)"},
		},
		"minimal": {
			info: Info{InstanceID: "abc"},
			want: []string{"Modules", "none"},
		},
		"degraded and long module list grows the box": {
			info: Info{Name: "orders", InstanceID: "abc",
				Modules: modules("opt-search", "postgres-master", "postgres-replica", "redis-cache", "kafka-consumer", "opt-search")},
			want: []string{"opt-search (degraded)"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tt.info.StartedIn = 1500 * time.Microsecond
			out := Render(tt.info, false)
			if strings.Contains(out, "\x1b[") {
				t.Errorf("color codes without color:\n%s", out)
			}
			for _, w := range tt.want {
				if !strings.Contains(out, w) {
					t.Errorf("banner missing %q:\n%s", w, out)
				}
			}
			for _, l := range strings.Split(out, "\n") {
				if top, ok := strings.CutPrefix(strings.TrimSpace(l), "╭"); ok {
					left := len(top) - len(strings.TrimLeft(top, "─"))
					right := len(top) - len(strings.TrimRight(strings.TrimSuffix(top, "╮"), "─")) - len("╮")
					if d := left - right; d < -len("─") || d > 0 {
						t.Errorf("title not centered (%d vs %d bytes of border):\n%s", left, right, out)
					}
				}
			}
			width := -1
			for _, l := range strings.Split(out, "\n") {
				trimmed := strings.TrimSpace(l)
				if !strings.HasPrefix(trimmed, "╭") && !strings.HasPrefix(trimmed, "│") && !strings.HasPrefix(trimmed, "╰") {
					continue
				}
				if w := utf8.RuneCountInString(l); width == -1 {
					width = w
				} else if w != width {
					t.Errorf("box line width %d, want %d:\n%s", w, width, out)
				}
			}
			if width < minBoxWidth {
				t.Errorf("box width %d, want >= %d:\n%s", width, minBoxWidth, out)
			}
		})
	}
}

func TestFileIsNotATerminal(t *testing.T) {
	t.Parallel()

	f, err := os.Create(filepath.Join(t.TempDir(), "out.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if isTerminal(f) {
		t.Error("isTerminal(file) = true: the banner would be printed into log files")
	}
}

func TestRenderColor(t *testing.T) {
	t.Parallel()

	if out := Render(Info{Name: "orders"}, true); !strings.Contains(out, "\x1b[") {
		t.Errorf("no color codes:\n%s", out)
	}
}
