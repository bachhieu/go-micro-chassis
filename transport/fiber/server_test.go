package fiberserver

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"go.uber.org/goleak"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	oteltrace "go.opentelemetry.io/otel/trace"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/app/health"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger"
)

func TestMain(m *testing.M) {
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

// useLogger makes l the logger of the process until the test ends. Tests that
// call it are not parallel.
func useLogger(t *testing.T, l *slog.Logger) {
	t.Helper()
	prev := slog.Default()
	logger.SetDefault(l)
	t.Cleanup(func() { logger.SetDefault(prev) })
}

// recordSpans records the spans of the global tracer provider, with
// traceparent as propagator, until the test ends. Tests that call it are not
// parallel.
func recordSpans(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	spans := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans))
	prevProvider, prevPropagator := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() {
		otel.SetTracerProvider(prevProvider)
		otel.SetTextMapPropagator(prevPropagator)
		_ = tp.Shutdown(context.Background())
	})
	return spans
}

type probes struct{ live, started, ready atomic.Bool }

func (p *probes) Live() bool    { return p.live.Load() }
func (p *probes) Started() bool { return p.started.Load() }
func (p *probes) Health(context.Context) health.Report {
	st := health.StatusUnhealthy
	if p.ready.Load() {
		st = health.StatusHealthy
	}
	return health.Aggregate([]health.Result{{Name: "db", Status: st}})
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

// start runs s on a free port and returns its base URL; the server is shut
// down when the test ends.
func start(t *testing.T, s *Server) string {
	t.Helper()
	if err := s.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	readyCh := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- s.Serve(context.Background(), func() { close(readyCh) }) }()
	select {
	case <-readyCh:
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
	})
	return "http://" + s.Addr()
}

// get returns the status, headers and body of GET url.
func get(t *testing.T, url string, header http.Header) (int, http.Header, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url, nil)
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
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, string(body)
}

func newTestServer(routes func(*fiber.App), opts ...Option) *Server {
	return New(routes, append([]Option{WithAddr("127.0.0.1:0")}, opts...)...)
}

func TestServeAndRequestID(t *testing.T) {
	t.Parallel()

	url := start(t, newTestServer(func(r *fiber.App) {
		r.Get("/", func(c fiber.Ctx) error { return c.SendString("hello " + RequestIDFrom(c.Context())) })
	}))

	status, header, body := get(t, url+"/", http.Header{RequestIDHeader: {"abc"}})
	if status != http.StatusOK || body != "hello abc" || header.Get(RequestIDHeader) != "abc" {
		t.Fatalf("got %d %q id=%q", status, body, header.Get(RequestIDHeader))
	}
	_, header, _ = get(t, url+"/", nil)
	if id := header.Get(RequestIDHeader); len(id) != 32 {
		t.Errorf("generated request ID = %q, want 32 hex chars", id)
	}
}

func TestShutdownDrainsInFlight(t *testing.T) {
	t.Parallel()

	entered := make(chan struct{})
	release := make(chan struct{})
	s := newTestServer(func(r *fiber.App) {
		r.Get("/", func(c fiber.Ctx) error {
			close(entered)
			<-release
			return c.SendString("done")
		})
	})
	url := start(t, s)

	got := make(chan string, 1)
	go func() {
		_, _, body := get(t, url+"/", nil)
		got <- body
	}()
	<-entered

	shut := make(chan error, 1)
	go func() { shut <- s.Shutdown(context.Background()) }()
	select {
	case err := <-shut:
		t.Fatalf("Shutdown returned %v before the in-flight request finished", err)
	default:
	}
	close(release)
	if body := <-got; body != "done" {
		t.Errorf("in-flight request got %q, want done", body)
	}
	if err := <-shut; err != nil {
		t.Errorf("Shutdown = %v", err)
	}
}

func TestHealth(t *testing.T) {
	t.Parallel()

	p := &probes{}
	p.live.Store(true)
	url := start(t, newTestServer(nil, WithHealth(p)))

	check := func(path string, want int) {
		t.Helper()
		if status, _, _ := get(t, url+path, nil); status != want {
			t.Errorf("GET %s = %d, want %d", path, status, want)
		}
	}
	check("/healthz", http.StatusOK)
	check("/startupz", http.StatusServiceUnavailable)
	check("/readyz", http.StatusServiceUnavailable)
	p.started.Store(true)
	p.ready.Store(true)
	check("/startupz", http.StatusOK)
	check("/readyz", http.StatusOK)
	if _, header, body := get(t, url+"/readyz", nil); !strings.HasPrefix(header.Get("Content-Type"), "application/json") ||
		strings.TrimSpace(body) != `{"status":"healthy","checks":[{"name":"db","status":"healthy"}]}` {
		t.Errorf("/readyz = %q (%s)", body, header.Get("Content-Type"))
	}
	p.live.Store(false)
	check("/healthz", http.StatusServiceUnavailable)
	check("/other", http.StatusNotFound)
}

func TestRecoverAndAccessLog(t *testing.T) {
	logs := &lockedWriter{}
	useLogger(t, slog.New(slog.NewTextHandler(logs, nil)))
	url := start(t, newTestServer(func(r *fiber.App) {
		r.Get("/panic", func(fiber.Ctx) error { panic("boom") })
		r.Get("/teapot", func(fiber.Ctx) error { return fiber.NewError(fiber.StatusTeapot, "short") })
	}))

	status, _, body := get(t, url+"/panic", nil)
	if status != http.StatusInternalServerError || strings.Contains(body, "boom") {
		t.Fatalf("panic: %d %q, want 500 without the panic value", status, body)
	}
	if status, _, _ = get(t, url+"/teapot", nil); status != http.StatusTeapot {
		t.Errorf("error handler status = %d, want 418", status)
	}
	out := logs.String()
	for _, want := range []string{"http handler panic", "panic=boom", "status=500", "path=/panic", "status=418"} {
		if !strings.Contains(out, want) {
			t.Errorf("log misses %q:\n%s", want, out)
		}
	}
}

func TestAddr(t *testing.T) {
	t.Parallel()

	withApp := app.ContextWithConfig(context.Background(), app.Config{Addr: ":9000"})
	tests := map[string]struct {
		opts []Option
		ctx  context.Context
		want string
	}{
		"default":         {ctx: context.Background(), want: DefaultAddr},
		"from app config": {ctx: withApp, want: ":9000"},
		"option wins":     {opts: []Option{WithAddr(":7000")}, ctx: withApp, want: ":7000"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := New(nil, tt.opts...)
			if err := s.Init(tt.ctx); err != nil {
				t.Fatal(err)
			}
			if s.cfg.Addr != tt.want {
				t.Errorf("addr = %q, want %q", s.cfg.Addr, tt.want)
			}
		})
	}
}

// TestConfigSection replaces the package config instance: not parallel.
func TestConfigSection(t *testing.T) {
	c, err := config.New(config.WithOverrides(map[string]any{"servers.web.addr": "127.0.0.1:9091", "servers.web.read_timeout": "7s"}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(config.ReplaceCfg(c))

	s := New(nil, WithName("web"))
	if err := s.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s.cfg.Addr != "127.0.0.1:9091" || s.App().Config().ReadTimeout != 7*time.Second {
		t.Errorf("config = %+v", s.cfg)
	}
}

func TestServeErrors(t *testing.T) {
	t.Parallel()

	if err := New(nil).Serve(context.Background(), func() {}); err == nil {
		t.Error("Serve before Init returned nil")
	}
	if err := New(nil).Shutdown(context.Background()); err != nil {
		t.Errorf("Shutdown before Serve = %v", err)
	}

	first := newTestServer(nil)
	start(t, first)
	used := newTestServer(nil, WithAddr(first.Addr()))
	if err := used.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	err := used.Serve(context.Background(), func() { t.Error("ready called") })
	if err == nil || errors.Is(err, context.Canceled) {
		t.Fatalf("Serve on a used port = %v", err)
	}
}

func TestTracing(t *testing.T) {
	spans := recordSpans(t)

	seen := make(chan string, 1)
	url := start(t, newTestServer(func(r *fiber.App) {
		r.Get("/orders", func(c fiber.Ctx) error {
			seen <- oteltrace.SpanContextFromContext(c.Context()).TraceID().String()
			return c.SendString("ok")
		})
	}))

	const traceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	status, _, _ := get(t, url+"/orders", http.Header{"Traceparent": {"00-" + traceID + "-00f067aa0ba902b7-01"}})
	if status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}
	if got := <-seen; got != traceID {
		t.Errorf("handler saw trace %s, want the incoming one", got)
	}
	ended := spans.Ended()
	if len(ended) != 1 || ended[0].SpanContext().TraceID().String() != traceID {
		t.Errorf("spans = %d, want 1 in trace %s", len(ended), traceID)
	}
}

func TestWithConfigAndWithoutAccessLog(t *testing.T) {
	logs := &lockedWriter{}
	useLogger(t, slog.New(slog.NewTextHandler(logs, nil)))
	cfg := DefaultConfig()
	cfg.Addr = ":1" // WithAddr wins, although it comes first
	cfg.ReadTimeout = 7 * time.Second
	s := newTestServer(func(r *fiber.App) {
		r.Get("/panic", func(fiber.Ctx) error { panic("boom") })
	}, WithConfig(cfg), WithoutAccessLog())
	url := start(t, s)

	if got := s.App().Config().ReadTimeout; got != cfg.ReadTimeout {
		t.Errorf("read timeout = %s, want %s", got, cfg.ReadTimeout)
	}
	if status, _, _ := get(t, url+"/panic", nil); status != http.StatusInternalServerError {
		t.Errorf("panic without access log = %d, want 500", status)
	}
	if out := logs.String(); strings.Contains(out, `"http request"`) || !strings.Contains(out, "http handler panic") {
		t.Errorf("want the panic and no access log:\n%s", out)
	}
}
