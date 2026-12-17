package lifecycle

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"testing"

	"github.com/bachhieu/go-micro-chassis/logger"
)

// The budgets of the architecture plan (section 10) are in docs/benchmarks/README.md.

// quiet drops what the lifecycle logs and prints until the benchmark ends.
func quiet(b *testing.B) {
	b.Helper()
	prev, stdout := slog.Default(), os.Stdout
	null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		b.Fatal(err)
	}
	logger.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	os.Stdout = null
	b.Cleanup(func() {
		os.Stdout = stdout
		_ = null.Close()
		logger.SetDefault(prev)
	})
}

func registered(b *testing.B, n int) *Lifecycle {
	b.Helper()
	l := newLifecycle()
	for i := range n {
		if err := l.Register(false, mod(fmt.Sprintf("module-%d", i))); err != nil {
			b.Fatal(err)
		}
	}
	return l
}

// BenchmarkStartup5Modules is the startup of an app with five modules.
func BenchmarkStartup5Modules(b *testing.B) {
	quiet(b)
	b.ReportAllocs()
	for b.Loop() {
		b.StopTimer()
		l := registered(b, 5)
		ctx, cancel := context.WithCancel(context.Background())
		l.Begin(cancel)
		b.StartTimer()
		if err := l.Start(ctx); err != nil {
			b.Fatal(err)
		}
		b.StopTimer()
		if err := l.Stop(ctx, nil); err != nil {
			b.Fatal(err)
		}
		cancel()
		b.StartTimer()
	}
}

// BenchmarkShutdown5Modules is the shutdown of an app with five modules.
func BenchmarkShutdown5Modules(b *testing.B) {
	quiet(b)
	b.ReportAllocs()
	for b.Loop() {
		b.StopTimer()
		l := registered(b, 5)
		ctx, cancel := context.WithCancel(context.Background())
		l.Begin(cancel)
		if err := l.Start(ctx); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		if err := l.Stop(ctx, nil); err != nil {
			b.Fatal(err)
		}
		b.StopTimer()
		cancel()
		b.StartTimer()
	}
}

// BenchmarkTransition is one state change of a module.
func BenchmarkTransition(b *testing.B) {
	l := registered(b, 1)
	m := l.modules[0]
	b.ReportAllocs()
	for b.Loop() {
		l.setModuleState(m, moduleRunning)
		l.setModuleState(m, moduleStopping)
	}
}

// BenchmarkHealth5Modules is one uncached health check of five modules.
func BenchmarkHealth5Modules(b *testing.B) {
	quiet(b)
	cfg := DefaultConfig()
	cfg.HealthCacheTTL = 0
	l := New(cfg)
	for i := range 5 {
		if err := l.Register(false, mod(fmt.Sprintf("module-%d", i))); err != nil {
			b.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l.Begin(cancel)
	if err := l.Start(ctx); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if !l.Health(ctx).Ready() {
			b.Fatal("not ready")
		}
	}
	b.StopTimer()
	_ = l.Stop(ctx, nil)
}
