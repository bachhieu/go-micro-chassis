package grpcserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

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

// testService is a hand-written service: Echo returns the request ID it
// saw, Panic panics, Fail returns err, Block waits until the client gives up.
type testService struct {
	entered chan struct{}
	err     error // returned by Fail
}

func (s *testService) desc() *grpc.ServiceDesc {
	handler := func(fn func(ctx context.Context) (*healthpb.HealthCheckResponse, error)) grpc.MethodHandler {
		return func(_ any, ctx context.Context, dec func(any) error, ic grpc.UnaryServerInterceptor) (any, error) {
			in := new(healthpb.HealthCheckRequest)
			if err := dec(in); err != nil {
				return nil, err
			}
			info := &grpc.UnaryServerInfo{FullMethod: "/test.Svc/x"}
			call := func(ctx context.Context, _ any) (any, error) { return fn(ctx) }
			if ic == nil {
				return call(ctx, in)
			}
			return ic(ctx, in, info, call)
		}
	}
	return &grpc.ServiceDesc{
		ServiceName: "test.Svc",
		HandlerType: (*any)(nil),
		Methods: []grpc.MethodDesc{
			{MethodName: "Echo", Handler: handler(func(ctx context.Context) (*healthpb.HealthCheckResponse, error) {
				return &healthpb.HealthCheckResponse{}, grpc.SetHeader(ctx, metadata.Pairs("seen", contract.RequestIDFrom(ctx)))
			})},
			{MethodName: "Panic", Handler: handler(func(context.Context) (*healthpb.HealthCheckResponse, error) {
				panic("boom")
			})},
			{MethodName: "Fail", Handler: handler(func(context.Context) (*healthpb.HealthCheckResponse, error) {
				return nil, s.err
			})},
			{MethodName: "Block", Handler: handler(func(ctx context.Context) (*healthpb.HealthCheckResponse, error) {
				close(s.entered)
				<-ctx.Done()
				return nil, ctx.Err()
			})},
		},
	}
}

// start runs s and returns a client connection to it; both are closed when
// the test ends.
func start(t *testing.T, s *Server) *grpc.ClientConn {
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
	conn, err := grpc.NewClient(s.Addr(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = conn.Close()
		_ = s.Shutdown(context.Background())
		if err := <-done; err != nil {
			t.Errorf("Serve after Shutdown = %v", err)
		}
	})
	return conn
}

func newTestServer(svc *testService, opts ...Option) *Server {
	opts = append([]Option{WithAddr("127.0.0.1:0")}, opts...)
	return New(func(s *grpc.Server) { s.RegisterService(svc.desc(), svc) }, opts...)
}

func invoke(ctx context.Context, conn *grpc.ClientConn, method string, opts ...grpc.CallOption) error {
	return conn.Invoke(ctx, "/test.Svc/"+method, &healthpb.HealthCheckRequest{}, &healthpb.HealthCheckResponse{}, opts...)
}

func TestRequestID(t *testing.T) {
	t.Parallel()

	conn := start(t, newTestServer(&testService{}))

	var header metadata.MD
	ctx := metadata.AppendToOutgoingContext(context.Background(), RequestIDKey, "abc")
	if err := invoke(ctx, conn, "Echo", grpc.Header(&header)); err != nil {
		t.Fatal(err)
	}
	if got := header.Get("seen"); len(got) != 1 || got[0] != "abc" {
		t.Errorf("handler saw request ID %v, want abc", got)
	}
	if got := header.Get(RequestIDKey); len(got) != 1 || got[0] != "abc" {
		t.Errorf("response request ID %v, want abc", got)
	}

	header = nil
	if err := invoke(context.Background(), conn, "Echo", grpc.Header(&header)); err != nil {
		t.Fatal(err)
	}
	if got := header.Get(RequestIDKey); len(got) != 1 || len(got[0]) != 32 {
		t.Errorf("generated request ID %v, want 32 hex chars", got)
	}
}

func TestRecover(t *testing.T) {
	var logs strings.Builder
	useLogger(t, slog.New(slog.NewTextHandler(&lockedWriter{w: &logs}, nil)))
	conn := start(t, newTestServer(&testService{}))

	err := invoke(context.Background(), conn, "Panic")
	if status.Code(err) != codes.Internal || strings.Contains(err.Error(), "boom") {
		t.Fatalf("Panic = %v, want Internal without the panic value", err)
	}
	if err := invoke(context.Background(), conn, "Echo"); err != nil {
		t.Fatalf("server unusable after panic: %v", err)
	}
	out := logs.String()
	for _, want := range []string{"grpc handler panic", "panic=boom", "code=Internal"} {
		if !strings.Contains(out, want) {
			t.Errorf("log misses %q:\n%s", want, out)
		}
	}
}

func TestHealth(t *testing.T) {
	t.Parallel()

	p := &probes{}
	p.live.Store(true)
	conn := start(t, newTestServer(&testService{}, WithHealth(p)))
	client := healthpb.NewHealthClient(conn)

	check := func(service string, want healthpb.HealthCheckResponse_ServingStatus) {
		t.Helper()
		resp, err := client.Check(context.Background(), &healthpb.HealthCheckRequest{Service: service})
		if err != nil {
			t.Fatalf("Check(%q) = %v", service, err)
		}
		if resp.GetStatus() != want {
			t.Errorf("Check(%q) = %v, want %v", service, resp.GetStatus(), want)
		}
	}
	check("", healthpb.HealthCheckResponse_NOT_SERVING)
	check(LivenessService, healthpb.HealthCheckResponse_SERVING)
	check(StartupService, healthpb.HealthCheckResponse_NOT_SERVING)
	p.ready.Store(true)
	p.started.Store(true)
	check("", healthpb.HealthCheckResponse_SERVING)
	check(StartupService, healthpb.HealthCheckResponse_SERVING)

	_, err := client.Check(context.Background(), &healthpb.HealthCheckRequest{Service: "other"})
	if status.Code(err) != codes.NotFound {
		t.Errorf("unknown service = %v, want NotFound", err)
	}
}

func TestShutdownForcesStopAfterDeadline(t *testing.T) {
	t.Parallel()

	svc := &testService{entered: make(chan struct{})}
	s := newTestServer(svc)
	conn := start(t, s)
	go func() { _ = invoke(context.Background(), conn, "Block") }()
	<-svc.entered

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := s.Shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Shutdown = %v, want deadline exceeded", err)
	}
}

// TestConfigSection replaces the package config instance: not parallel.
func TestConfigSection(t *testing.T) {
	c, err := config.New(config.WithOverrides(map[string]any{"servers.grpc.addr": "127.0.0.1:0", "servers.grpc.reflection": true}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(config.ReplaceCfg(c))

	s := New(nil)
	if err := s.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s.cfg.Addr != "127.0.0.1:0" || !s.cfg.Reflection {
		t.Errorf("config = %+v", s.cfg)
	}
	if _, ok := s.srv.GetServiceInfo()["grpc.reflection.v1.ServerReflection"]; !ok {
		t.Error("reflection not registered")
	}
}

func TestServeBeforeInit(t *testing.T) {
	t.Parallel()

	if err := New(nil).Serve(context.Background(), func() {}); err == nil {
		t.Fatal("Serve before Init returned nil")
	}
}

func TestTracing(t *testing.T) {
	spans := recordSpans(t)

	conn := start(t, newTestServer(&testService{}, WithHealth(&probes{})))
	ctx := metadata.AppendToOutgoingContext(context.Background(),
		"traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	if err := invoke(ctx, conn, "Echo"); err != nil {
		t.Fatal(err)
	}
	_, _ = healthpb.NewHealthClient(conn).Check(context.Background(), &healthpb.HealthCheckRequest{})

	ended := spans.Ended()
	if len(ended) != 1 {
		t.Fatalf("got %d spans, want 1 (health checks are not traced)", len(ended))
	}
	if got := ended[0].SpanContext().TraceID().String(); got != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Errorf("trace ID = %s, want the incoming one", got)
	}
	if ended[0].Name() != "test.Svc/Echo" {
		t.Errorf("span name = %q, want test.Svc/Echo", ended[0].Name())
	}
}

func TestWithConfigAccessLogOff(t *testing.T) {
	var logs strings.Builder
	useLogger(t, slog.New(slog.NewTextHandler(&lockedWriter{w: &logs}, nil)))
	s := newTestServer(&testService{},
		WithConfig(Config{Addr: ":1", Reflection: true})) // WithAddr wins, although it comes first
	conn := start(t, s)

	if _, ok := s.srv.GetServiceInfo()["grpc.reflection.v1.ServerReflection"]; !ok {
		t.Error("reflection from WithConfig is not registered")
	}
	if err := invoke(context.Background(), conn, "Panic"); status.Code(err) != codes.Internal {
		t.Errorf("Panic without access log = %v, want Internal", err)
	}
	if out := logs.String(); strings.Contains(out, `"grpc call"`) || !strings.Contains(out, "grpc handler panic") {
		t.Errorf("want the panic and no access log:\n%s", out)
	}
}

// TestAccessLogConfig replaces the package config instance: not parallel.
func TestAccessLogConfig(t *testing.T) {
	for value, want := range map[any]bool{nil: true, true: true, false: false} {
		t.Run(fmt.Sprint(value), func(t *testing.T) {
			section := map[string]any{}
			if value != nil {
				section["servers.grpc.access_log"] = value
			}
			c, err := config.New(config.WithOverrides(section))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(config.ReplaceCfg(c))
			var logs strings.Builder
			useLogger(t, slog.New(slog.NewTextHandler(&lockedWriter{w: &logs}, nil)))

			s := newTestServer(&testService{})
			_ = invoke(context.Background(), start(t, s), "Echo")
			if err := s.Shutdown(context.Background()); err != nil { // the call has returned
				t.Fatal(err)
			}
			if got := strings.Contains(logs.String(), "grpc call"); got != want {
				t.Errorf("access log = %v, want %v:\n%s", got, want, logs.String())
			}
		})
	}
}

func TestSlowCallIsLogged(t *testing.T) {
	var logs strings.Builder
	useLogger(t, slog.New(slog.NewTextHandler(&lockedWriter{w: &logs}, nil)))
	s := newTestServer(&testService{entered: make(chan struct{})}, WithConfig(Config{SlowThreshold: 10 * time.Millisecond}))
	conn := start(t, s)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_ = invoke(ctx, conn, "Block")
	if err := s.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if out := logs.String(); !strings.Contains(out, `level=WARN msg="grpc call"`) || !strings.Contains(out, "slow=true") {
		t.Errorf("slow call not logged:\n%s", out)
	}
}
