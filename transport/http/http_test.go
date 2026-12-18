package httpserver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/app/health"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/contract"
	"github.com/bachhieu/go-micro-chassis/logger"
)

func TestMain(m *testing.M) {
	// The default handler of slog cannot be restored once replaced: start
	// from another one, which also keeps the output quiet.
	logger.SetDefault(slog.New(slog.DiscardHandler))
	chassistest.VerifyTestMain(m)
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

func TestServeAndShutdown(t *testing.T) {
	t.Parallel()

	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "hello "+contract.RequestIDFrom(r.Context()))
	})
	url := start(t, New(h, WithAddr("127.0.0.1:0")))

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
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(entered)
		<-release
		_, _ = io.WriteString(w, "done")
	})
	s := New(h, WithAddr("127.0.0.1:0"))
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

func TestShutdownDeadline(t *testing.T) {
	t.Parallel()

	entered := make(chan struct{})
	h := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(entered)
		<-r.Context().Done() // ends when the connection is closed
	})
	s := New(h, WithAddr("127.0.0.1:0"))
	url := start(t, s)
	go func() {
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, url, nil)
		if resp, err := http.DefaultClient.Do(req); err == nil {
			_ = resp.Body.Close()
		}
	}()
	<-entered

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := s.Shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Shutdown = %v, want deadline exceeded", err)
	}
}

func TestHealth(t *testing.T) {
	t.Parallel()

	p := &probes{}
	p.live.Store(true)
	url := start(t, New(http.NotFoundHandler(), WithAddr("127.0.0.1:0"), WithHealth(p)))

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
	if _, _, body := get(t, url+"/readyz", nil); body != "ok\n" {
		t.Errorf("/readyz = %q, want ok without the modules", body)
	}
	p.live.Store(false)
	check("/healthz", http.StatusServiceUnavailable)
	check("/other", http.StatusNotFound)
}

func TestHealthReport(t *testing.T) {
	t.Parallel()

	p := &probes{}
	url := start(t, New(http.NotFoundHandler(), WithAddr("127.0.0.1:0"), WithHealthReport(p)))
	if status, _, _ := get(t, url+"/readyz", nil); status != http.StatusServiceUnavailable {
		t.Errorf("GET /readyz = %d, want 503", status)
	}
	p.ready.Store(true)
	if _, header, body := get(t, url+"/readyz", nil); !strings.HasPrefix(header.Get("Content-Type"), "application/json") ||
		strings.TrimSpace(body) != `{"status":"healthy","checks":[{"name":"db","status":"healthy"}]}` {
		t.Errorf("/readyz = %q (%s)", body, header.Get("Content-Type"))
	}
}

func TestRecover(t *testing.T) {
	var logs strings.Builder
	useLogger(t, slog.New(slog.NewTextHandler(&logs, nil)))
	h := RequestID(AccessLog(Recover(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("boom")
	})), contract.AccessLog{Enabled: true}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/x", nil))

	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "boom") || strings.Contains(rec.Body.String(), "goroutine") {
		t.Errorf("panic leaked to the client: %q", rec.Body.String())
	}
	out := logs.String()
	for _, want := range []string{"http handler panic", "panic=boom", "status=500", "path=/x"} {
		if !strings.Contains(out, want) {
			t.Errorf("log misses %q:\n%s", want, out)
		}
	}
}

func TestRequestIDInEveryLog(t *testing.T) {
	var logs bytes.Buffer
	log, closeLog, err := logger.NewSlog(logger.DefaultConfig(), logger.WithStdout(&logs))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeLog() })
	useLogger(t, log)

	s := New(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		logger.Info(r.Context(), "in handler")
	}))
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/", nil)
	req.Header.Set(RequestIDHeader, "abc")
	s.routes().ServeHTTP(httptest.NewRecorder(), req)

	lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("got %d records, want the handler's and the access log:\n%s", len(lines), logs.String())
	}
	for _, line := range lines {
		if strings.Count(line, `"request_id":"abc"`) != 1 {
			t.Errorf("want request_id once: %s", line)
		}
	}
}

func TestAddr(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		opts []Option
		ctx  context.Context
		want string
	}{
		"default":         {ctx: context.Background(), want: DefaultAddr},
		"from app config": {ctx: app.ContextWithConfig(context.Background(), app.Config{Addr: ":9000"}), want: ":9000"},
		"option wins":     {opts: []Option{WithAddr(":7000")}, ctx: app.ContextWithConfig(context.Background(), app.Config{Addr: ":9000"}), want: ":7000"},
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
	c, err := config.New(config.WithOverrides(map[string]any{
		"servers.http-admin.addr":         "127.0.0.1:9090",
		"servers.http-admin.read_timeout": "7s",
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(config.ReplaceCfg(c))

	s := New(nil, WithName("http-admin"))
	if err := s.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s.cfg.Addr != "127.0.0.1:9090" || s.cfg.ReadTimeout != 7*time.Second || s.cfg.WriteTimeout != DefaultConfig().WriteTimeout {
		t.Errorf("config = %+v", s.cfg)
	}

	bad, err := config.New(config.WithOverrides(map[string]any{"servers.http.unknown": 1}))
	if err != nil {
		t.Fatal(err)
	}
	config.ReplaceCfg(bad)
	if err := New(nil).Init(context.Background()); err == nil {
		t.Error("unknown key accepted")
	}
}

func TestServeAddressInUse(t *testing.T) {
	t.Parallel()

	var lc net.ListenConfig
	ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	s := New(nil, WithAddr(ln.Addr().String()))
	if err := s.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := s.Serve(context.Background(), func() { t.Error("ready called") }); err == nil {
		t.Fatal("Serve on a used port returned nil")
	}
}

func TestTracing(t *testing.T) {
	spans := recordSpans(t)

	var logs bytes.Buffer
	cfg := logger.DefaultConfig()
	cfg.Format = "json"
	log, closeLog, err := logger.NewSlog(cfg, logger.WithStdout(&logs))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeLog() })
	useLogger(t, log)

	s := New(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boom") }),
		WithName("http-main"))
	const parent = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/orders", nil)
	req.Header.Set("traceparent", parent)
	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, req)

	ended := spans.Ended()
	if len(ended) != 1 {
		t.Fatalf("got %d spans, want 1", len(ended))
	}
	span := ended[0]
	if got := span.SpanContext().TraceID().String(); got != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Errorf("trace ID = %s, want the incoming one", got)
	}
	if got := span.Parent().SpanID().String(); got != "00f067aa0ba902b7" {
		t.Errorf("parent span = %s, want the incoming one", got)
	}
	if span.Status().Code != codes.Error {
		t.Errorf("span status = %v, want Error for a 500", span.Status())
	}
	if !strings.Contains(logs.String(), `"trace_id":"4bf92f3577b34da6a3ce929d0e0e4736"`) {
		t.Errorf("access log misses the trace ID:\n%s", logs.String())
	}
}

// TestAccessLogConfig replaces the package config instance: not parallel.
func TestAccessLogConfig(t *testing.T) {
	for value, want := range map[any]bool{nil: true, true: true, false: false} {
		t.Run(fmt.Sprint(value), func(t *testing.T) {
			section := map[string]any{}
			if value != nil {
				section["servers.http.access_log"] = value
			}
			c, err := config.New(config.WithOverrides(section))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(config.ReplaceCfg(c))
			var logs bytes.Buffer
			useLogger(t, slog.New(slog.NewTextHandler(&logs, nil)))

			s := New(nil)
			if err := s.Init(context.Background()); err != nil {
				t.Fatal(err)
			}
			s.routes().ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/orders/1", nil))
			if got := strings.Contains(logs.String(), "path=/orders/1"); got != want {
				t.Errorf("access log = %v, want %v:\n%s", got, want, logs.String())
			}
		})
	}
}

func TestSlowRequestIsLogged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var logs bytes.Buffer
		useLogger(t, slog.New(slog.NewTextHandler(&logs, nil)))
		cfg := DefaultConfig()
		cfg.AccessLog = false
		h := New(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/slow" {
				time.Sleep(cfg.SlowThreshold)
			}
		}), WithConfig(cfg)).routes()

		for _, path := range []string{"/fast", "/slow"} {
			h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(context.Background(), http.MethodGet, path, nil))
		}
		if out := logs.String(); strings.Contains(out, "/fast") || !strings.Contains(out, "level=WARN") || !strings.Contains(out, "path=/slow status=200 bytes=0 duration=1s") {
			t.Errorf("want only the slow request:\n%s", out)
		}
	})
}

// TestSpanIsNamedAfterRoute: the server span carries the pattern the service's
// mux matched, not "/" of the mux of the probes, also behind middleware that
// copies the request.
func TestSpanIsNamedAfterRoute(t *testing.T) {
	spans := recordSpans(t)

	mux := http.NewServeMux()
	mux.HandleFunc("POST /orders/{id}", func(http.ResponseWriter, *http.Request) {})
	copying := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(context.WithoutCancel(r.Context())))
		})
	}
	tests := []struct {
		name    string
		handler http.Handler
		path    string
		want    string
	}{
		{name: "mux", handler: mux, path: "/orders/7", want: "POST /orders/{id}"},
		{name: "mux behind copying middleware", handler: copying(Route(mux)), path: "/orders/7", want: "POST /orders/{id}"},
		{name: "no route", handler: mux, path: "/nothing", want: "POST /"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spans.Reset()
			p := &probes{}
			s := New(tt.handler, WithHealth(p))
			req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, tt.path, nil)
			s.routes().ServeHTTP(httptest.NewRecorder(), req)

			ended := spans.Ended()
			if len(ended) != 1 {
				t.Fatalf("got %d spans, want 1", len(ended))
			}
			if got := ended[0].Name(); got != tt.want {
				t.Errorf("span name = %q, want %q", got, tt.want)
			}
		})
	}
}
