package app

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestRenderBannerBoxIsAligned(t *testing.T) {
	t.Parallel()

	runs := func(names ...string) []*moduleRun {
		out := make([]*moduleRun, len(names))
		for i, n := range names {
			out[i] = &moduleRun{name: n, optional: strings.HasPrefix(n, "opt-")}
		}
		return out
	}
	tests := map[string]struct {
		cfg      Config
		runs     []*moduleRun
		degraded []string
		want     []string
	}{
		"full": {
			cfg:  Config{Name: "orders", Version: "1.0.0", Environment: "dev", Datacenter: "hn1", Addr: ":8080", InstanceID: "abc"},
			runs: runs("db", "opt-cache"),
			want: []string{"orders · 1.0.0 · dev", "Datacenter", "hn1", "Addr", ":8080", "db, opt-cache (optional)"},
		},
		"minimal": {
			cfg:  Config{InstanceID: "abc"},
			want: []string{"Modules", "none"},
		},
		"degraded and long module list grows the box": {
			cfg:      Config{Name: "orders", InstanceID: "abc"},
			runs:     runs("postgres-master", "postgres-replica", "redis-cache", "kafka-consumer", "opt-search"),
			degraded: []string{"opt-search"},
			want:     []string{"opt-search (degraded)"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := &App{cfg: tt.cfg}
			out := a.renderBanner(tt.runs, tt.degraded, 1500*time.Microsecond, false)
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

// bannerModule is a module with no background work; failInit makes Init fail.
type bannerModule struct {
	name     string
	failInit bool
}

func (m bannerModule) Name() string { return m.name }

func (m bannerModule) Init(context.Context) error {
	if m.failInit {
		return errors.New("down")
	}
	return nil
}

func (bannerModule) Start(context.Context, func()) error { return nil }
func (bannerModule) Stop(context.Context) error          { return nil }

func TestBanner(t *testing.T) {
	t.Parallel()

	on, off := true, false
	tests := map[string]struct {
		banner    bannerConfig
		wantPrint bool
		wantColor bool
	}{
		"auto, not a terminal": {bannerConfig{}, false, false},
		"forced on, no color":  {bannerConfig{enabled: &on, color: &off}, true, false},
		"forced on, color":     {bannerConfig{enabled: &on, color: &on}, true, true},
		"forced off":           {bannerConfig{enabled: &off}, false, false},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var out bytes.Buffer
			tt.banner.out = &out
			a := newTestApp(WithName("orders"), WithVersion("2.0.0"))
			a.banner = tt.banner
			_ = a.Register(bannerModule{name: "db"})
			_ = a.RegisterOptional(bannerModule{name: "cache", failInit: true})

			ctx, cancel := context.WithCancel(context.Background())
			done := runApp(ctx, a)
			waitRunning(t, a)
			cancel()
			_ = result(t, done)

			got := out.String()
			if !tt.wantPrint {
				if got != "" {
					t.Errorf("banner printed: %q", got)
				}
				return
			}
			for _, want := range []string{"orders", "2.0.0", a.Config().InstanceID, "PID", "GOMAXPROCS", "db", "cache", "degraded", "Started in"} {
				if !strings.Contains(got, want) {
					t.Errorf("banner missing %q:\n%s", want, got)
				}
			}
			if strings.Contains(got, "\x1b[") != tt.wantColor {
				t.Errorf("color = %v, want %v:\n%q", !tt.wantColor, tt.wantColor, got)
			}
		})
	}
}
