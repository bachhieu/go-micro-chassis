package fiberserver

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"go.uber.org/goleak"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// The server reads the config of the process, so no test here is parallel.

func TestMain(m *testing.M) {
	// The first call sets the options of the app, and every request makes one.
	app.Instance(app.WithHealthCacheTTL(0), app.WithDrainDelay(0))
	// The default handler of slog cannot be restored once replaced: start
	// from another one, which also keeps the output quiet.
	logger.SetDefault(slog.New(slog.DiscardHandler))
	chassistest.VerifyTestMain(m,
		// fasthttp keeps a process-wide date updater, and its worker pool
		// cleaner exits only after its idle sleep once the server stops.
		goleak.IgnoreAnyFunction("github.com/valyala/fasthttp.updateServerDate.func1"),
		goleak.IgnoreAnyFunction("github.com/valyala/fasthttp.(*workerPool).Start.func2"),
	)
}

// useConfig makes section the section servers.fiber until the test ends.
func useConfig(t *testing.T, section map[string]any) {
	t.Helper()
	c, err := config.New(
		config.WithOverrides(map[string]any{"servers": map[string]any{"fiber": section}}),
		config.WithAllowUnknownKeys(), // as the config of the process
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(config.ReplaceCfg(c))
}

// recordLogs records what the process logs until the test ends.
func recordLogs(t *testing.T) *lockedWriter {
	t.Helper()
	logs := &lockedWriter{}
	prev := slog.Default()
	logger.SetDefault(slog.New(slog.NewTextHandler(logs, nil)))
	t.Cleanup(func() { logger.SetDefault(prev) })
	return logs
}

// lockedWriter serializes writes from server goroutines and the test.
type lockedWriter struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedWriter) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// freeAddr returns an address nothing listens on.
func freeAddr(t *testing.T) string {
	t.Helper()
	ln := listen(t)
	defer ln.Close()
	return ln.Addr().String()
}

func listen(t *testing.T) net.Listener {
	t.Helper()
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return ln
}

// start serves routes with section as config and returns the server and its
// base URL. The server is shut down when the test ends.
func start(t *testing.T, section map[string]any, routes func(*fiber.App)) (*Server, string) {
	t.Helper()
	if section == nil {
		section = map[string]any{}
	}
	section["addr"] = freeAddr(t)
	useConfig(t, section)
	s := New(routes)
	if err := s.Init(t.Context()); err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- s.Serve(context.Background(), func() { close(ready) }) }()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("Serve = %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("server not ready")
	}
	t.Cleanup(func() {
		_ = s.Shutdown(context.Background())
		if err := <-done; err != nil {
			t.Errorf("Serve after Shutdown = %v", err)
		}
		http.DefaultClient.CloseIdleConnections()
	})
	return s, "http://" + s.Addr()
}

// do sends a request and returns the response; the caller closes its body. It
// gives up after 5s.
func do(t *testing.T, method, url string, header http.Header) *http.Response {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, method, url, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range header {
		req.Header[k] = v
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// get returns the status, headers and body of GET url.
func get(t *testing.T, url string, header http.Header) (int, http.Header, string) {
	t.Helper()
	resp := do(t, http.MethodGet, url, header)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, resp.Header, string(body)
}

func TestInitReadsConfig(t *testing.T) {
	tests := []struct {
		name    string
		section map[string]any
		addr    string
		read    time.Duration
		body    int
	}{
		{name: "defaults", addr: DefaultAddr, read: 30 * time.Second, body: 4 << 20},
		{name: "set", section: map[string]any{"addr": ":9091", "read_timeout": "7s", "body_limit": 10}, addr: ":9091", read: 7 * time.Second, body: 10},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useConfig(t, tt.section)
			s := New(nil)
			if s.App() != nil || s.Addr() != "" {
				t.Error("App or Addr is set before Init")
			}
			if err := s.Init(t.Context()); err != nil {
				t.Fatal(err)
			}
			cfg := s.App().Config()
			if s.Addr() != tt.addr || cfg.ReadTimeout != tt.read || cfg.BodyLimit != tt.body {
				t.Errorf("addr=%q read=%s body=%d, want %q %s %d", s.Addr(), cfg.ReadTimeout, cfg.BodyLimit, tt.addr, tt.read, tt.body)
			}
		})
	}
}

func TestInitRejectsBadConfig(t *testing.T) {
	for name, section := range map[string]map[string]any{
		"timeout": {"read_timeout": "soon"},
		"cors":    {"cors": map[string]any{"allow_origins": []string{"admin.example.com"}}},
	} {
		t.Run(name, func(t *testing.T) {
			useConfig(t, section)
			if err := New(nil).Init(t.Context()); err == nil {
				t.Error("Init = nil, want an error")
			}
		})
	}
}

func TestServeLogsItsAddress(t *testing.T) {
	logs := recordLogs(t)
	s, _ := start(t, nil, nil)
	got := logs.String()
	if !strings.Contains(got, "fiber server listening") || !strings.Contains(got, "addr="+s.Addr()) {
		t.Errorf("logs = %s", got)
	}
}

func TestServeOnUsedPortIsNotReady(t *testing.T) {
	ln := listen(t)
	defer ln.Close()
	useConfig(t, map[string]any{"addr": ln.Addr().String()})
	s := New(nil)
	if err := s.Init(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := s.Serve(t.Context(), func() { t.Error("ready called") }); err == nil {
		t.Error("Serve = nil, want address in use")
	}
}

func TestServeBeforeInit(t *testing.T) {
	if err := New(nil).Serve(t.Context(), func() { t.Error("ready called") }); err == nil {
		t.Error("Serve = nil, want an error")
	}
	if err := New(nil).Shutdown(t.Context()); err != nil {
		t.Errorf("Shutdown = %v", err)
	}
}

func TestShutdownDrainsInFlight(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	s, url := start(t, nil, func(r *fiber.App) {
		r.Get("/", func(c fiber.Ctx) error {
			close(entered)
			<-release
			return c.SendString("done")
		})
	})

	got := make(chan string, 1)
	go func() {
		_, _, body := get(t, url+"/", nil)
		got <- body
	}()
	<-entered

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if err := s.Shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Shutdown with a request in flight = %v, want deadline exceeded", err)
	}
	close(release)
	if body := <-got; body != "done" {
		t.Errorf("in-flight request got %q, want done", body)
	}
}

// TestHealth runs the App of the process, which runs once.
func TestHealth(t *testing.T) {
	a := app.Instance(app.WithDrainDelay(0))
	if a.Started() {
		t.Skip("the app of the process has already run")
	}
	_, url := start(t, nil, nil)
	check := func(when, path string, want int) {
		t.Helper()
		body := "ok\n"
		if want != http.StatusOK {
			body = "unavailable\n"
		}
		if status, _, got := get(t, url+path, nil); status != want || got != body {
			t.Errorf("%s: GET %s = %d %q, want %d %q", when, path, status, got, want, body)
		}
	}

	check("before Run", "/healthz", http.StatusOK)
	check("before Run", "/startupz", http.StatusServiceUnavailable)
	check("before Run", "/readyz", http.StatusServiceUnavailable)

	db := chassistest.NewFakeModule("db")
	if err := a.Register(db); err != nil {
		t.Fatal(err)
	}
	chassistest.Start(t, a)
	check("running", "/startupz", http.StatusOK)
	check("running", "/readyz", http.StatusOK)

	db.SetHealthError(errors.New("down"))
	check("db down", "/healthz", http.StatusOK)
	check("db down", "/readyz", http.StatusServiceUnavailable)

	resp := do(t, http.MethodPost, url+"/readyz", nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("POST /readyz = %d, want 404", resp.StatusCode)
	}
}
