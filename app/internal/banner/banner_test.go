package banner

import (
	"math"
	"slices"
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
				Hostname: "host-a", Node: "node-1", PodName: "orders-7d9", PodIP: "10.1.2.3",
				Chassis: "v0.5.0", CommitTime: time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC),
				Modules: modules("", "db", "opt-cache")},
			want: []string{"orders · 1.0.0 · dev", "Datacenter", "hn1", "Addr", ":8080", "host-a", "node-1", "orders-7d9", "10.1.2.3", "v0.5.0", "2026-12-16 08:00:00", "db, opt-cache (optional)"},
		},
		"minimal": {
			info: Info{InstanceID: "abc"},
			want: []string{"Modules", "none", "GOMEMLIMIT"},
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

func TestMemoryLimit(t *testing.T) {
	t.Parallel()

	tests := map[int64]string{
		math.MaxInt64:   "none", // no limit
		450 << 20:       "450MiB",
		2 << 30:         "2048MiB",
		450<<20 + 1<<19: "450.5MiB",
	}
	for bytes, want := range tests {
		if got := memoryLimit(bytes); got != want {
			t.Errorf("memoryLimit(%d) = %q, want %q", bytes, got, want)
		}
	}
}

func TestRenderColor(t *testing.T) {
	t.Parallel()

	if out := Render(Info{Name: "orders"}, true); !strings.Contains(out, "\x1b[") {
		t.Errorf("no color codes:\n%s", out)
	}
}

func TestRenderGroupsModulesByCategory(t *testing.T) {
	t.Parallel()

	out := Render(Info{Modules: []Module{
		{Name: "sqldb", Category: "database"},
		{Name: "emails", Category: "worker"},
		{Name: "redb", Category: "database", Optional: true},
		{Name: "mine"},
	}}, false)
	var got []string
	for _, l := range strings.Split(out, "\n") {
		l = strings.Join(strings.Fields(strings.Trim(strings.TrimSpace(l), "│")), " ")
		for _, c := range []string{"database ", "worker ", "other "} {
			if strings.HasPrefix(l, c) {
				got = append(got, l)
			}
		}
	}
	want := []string{"database sqldb, redb (optional)", "worker emails", "other mine"}
	if !slices.Equal(got, want) {
		t.Errorf("modules = %q, want %q:\n%s", got, want, out)
	}
}
