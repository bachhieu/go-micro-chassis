package grpcclient

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/resolver"
	"google.golang.org/grpc/resolver/manual"
	"google.golang.org/grpc/status"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/contract"
	"github.com/bachhieu/go-micro-chassis/internal/clients"
	"github.com/bachhieu/go-micro-chassis/logger"
	"github.com/bachhieu/go-micro-chassis/resilience/circuitbreaker"
)

func TestMain(m *testing.M) {
	logger.SetDefault(slog.New(slog.DiscardHandler))
	chassistest.VerifyTestMain(m)
}

// server is a health service that counts its calls and notes the request ID. The
// first fails calls get code; a call for "slow" waits until it is canceled.
type server struct {
	healthpb.UnimplementedHealthServer

	calls     atomic.Int32
	fails     int32
	code      codes.Code
	requestID atomic.Value
}

func (s *server) note(ctx context.Context) {
	if v := metadata.ValueFromIncomingContext(ctx, RequestIDKey); len(v) > 0 {
		s.requestID.Store(v[0])
	}
}

func (s *server) Check(ctx context.Context, req *healthpb.HealthCheckRequest) (*healthpb.HealthCheckResponse, error) {
	s.note(ctx)
	if n := s.calls.Add(1); n <= s.fails {
		return nil, status.Error(s.code, "failed")
	}
	if req.GetService() == "slow" {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return &healthpb.HealthCheckResponse{}, nil
}

func (s *server) Watch(_ *healthpb.HealthCheckRequest, ss grpc.ServerStreamingServer[healthpb.HealthCheckResponse]) error {
	s.note(ss.Context())
	return ss.Send(&healthpb.HealthCheckResponse{})
}

// serve runs s and returns its address.
func serve(t *testing.T, s *server) string {
	t.Helper()
	var lc net.ListenConfig
	ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer()
	healthpb.RegisterHealthServer(srv, s)
	done := make(chan struct{})
	go func() { defer close(done); _ = srv.Serve(ln) }()
	t.Cleanup(func() { srv.Stop(); <-done })
	return ln.Addr().String()
}

func connect(t *testing.T, cfg ClientConfig) healthpb.HealthClient {
	t.Helper()
	cfg.Insecure = true
	conn, err := New("orders", cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return healthpb.NewHealthClient(conn)
}

func check(ctx context.Context, c healthpb.HealthClient, service string) error {
	_, err := c.Check(ctx, &healthpb.HealthCheckRequest{Service: service})
	return err
}

func TestRequestIDAndTimeout(t *testing.T) {
	t.Parallel()
	s := &server{}
	cfg := DefaultClientConfig()
	cfg.Target, cfg.Timeout = serve(t, s), 100*time.Millisecond
	c := connect(t, cfg)

	ctx, _ := contract.Ensure(context.Background(), "abc")
	if err := check(ctx, c, "slow"); status.Code(err) != codes.DeadlineExceeded || s.requestID.Load() != "abc" {
		t.Errorf("slow call = %v, request ID %v; want DeadlineExceeded and abc", err, s.requestID.Load())
	}
	ctx, _ = contract.Ensure(context.Background(), "def")
	stream, err := c.Watch(ctx, &healthpb.HealthCheckRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for err == nil {
		_, err = stream.Recv()
	}
	if s.requestID.Load() != "def" {
		t.Errorf("request ID of the stream = %v, want def", s.requestID.Load())
	}
	ctx = metadata.AppendToOutgoingContext(ctx, RequestIDKey, "own")
	if err := check(ctx, c, "slow"); err == nil || s.requestID.Load() != "own" {
		t.Errorf("request ID = %v, want the one of the caller", s.requestID.Load())
	}
}

func TestRetry(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		methods []string
		code    codes.Code
		calls   int32
		want    codes.Code
	}{
		{name: "off", code: codes.Unavailable, calls: 1, want: codes.Unavailable},
		{name: "method", methods: []string{"/grpc.health.v1.Health/Check"}, code: codes.Unavailable, calls: 3},
		{name: "service", methods: []string{"/grpc.health.v1.Health/"}, code: codes.Unavailable, calls: 3},
		{name: "another method", methods: []string{"/grpc.health.v1.Health/Watch"}, code: codes.Unavailable, calls: 1, want: codes.Unavailable},
		{name: "another code", methods: []string{"/grpc.health.v1.Health/"}, code: codes.Internal, calls: 1, want: codes.Internal},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := &server{fails: 2, code: tt.code}
			cfg := DefaultClientConfig()
			cfg.Target = serve(t, s)
			cfg.Retry.Methods, cfg.Retry.InitialInterval = tt.methods, time.Millisecond
			if err := check(context.Background(), connect(t, cfg), ""); status.Code(err) != tt.want || s.calls.Load() != tt.calls {
				t.Errorf("%d calls, %v; want %d, %v", s.calls.Load(), err, tt.calls, tt.want)
			}
		})
	}
}

func TestBreakerOpens(t *testing.T) {
	t.Parallel()
	for code, opens := range map[codes.Code]bool{codes.Internal: true, codes.NotFound: false} {
		s := &server{fails: 100, code: code}
		cfg := DefaultClientConfig()
		cfg.Target, cfg.Breaker.FailureThreshold = serve(t, s), 2
		c := connect(t, cfg)
		var err error
		for range 3 {
			err = check(context.Background(), c, "")
		}
		if errors.Is(err, circuitbreaker.ErrOpen) != opens {
			t.Errorf("%v: third call = %v, want open %v", code, err, opens)
		}
	}
}

// TestSpreadsCallsOverServers registers a resolver, which no connection may be
// made during: not parallel.
func TestSpreadsCallsOverServers(t *testing.T) {
	servers := []*server{{}, {}}
	r := manual.NewBuilderWithScheme("chassistest")
	var addrs []resolver.Address
	for _, s := range servers {
		addrs = append(addrs, resolver.Address{Addr: serve(t, s)})
	}
	r.InitialState(resolver.State{Addresses: addrs})
	resolver.Register(r)

	cfg := DefaultClientConfig()
	cfg.Target = "chassistest:///orders"
	c := connect(t, cfg)
	deadline := time.Now().Add(5 * time.Second)
	for servers[0].calls.Load() == 0 || servers[1].calls.Load() == 0 {
		if err := check(context.Background(), c, ""); err != nil {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			t.Fatalf("calls = %d and %d, want both servers to get some", servers[0].calls.Load(), servers[1].calls.Load())
		}
	}
}

func TestTLSByDefault(t *testing.T) {
	t.Parallel()
	cfg := DefaultClientConfig()
	cfg.Target, cfg.Timeout = serve(t, &server{}), time.Second
	conn, err := New("orders", cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := check(context.Background(), healthpb.NewHealthClient(conn), ""); err == nil {
		t.Error("a server without TLS was accepted")
	}
}

// TestLog replaces the logger of the process: not parallel.
func TestLog(t *testing.T) {
	var logs bytes.Buffer
	prev := slog.Default()
	logger.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { logger.SetDefault(prev) })
	cfg := DefaultClientConfig()
	cfg.Target, cfg.AccessLog = serve(t, &server{}), true
	if err := check(context.Background(), connect(t, cfg), ""); err != nil {
		t.Fatal(err)
	}
	if want := "client=orders method=/grpc.health.v1.Health/Check code=OK"; !strings.Contains(logs.String(), want) {
		t.Errorf("log = %q, want %q", logs.String(), want)
	}
}

func TestValidate(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*ClientConfig){
		"no target":      func(c *ClientConfig) { c.Target = "" },
		"timeout":        func(c *ClientConfig) { c.Timeout = 0 },
		"keepalive":      func(c *ClientConfig) { c.KeepaliveTime = time.Second },
		"method":         func(c *ClientConfig) { c.Retry.Methods = []string{"Get"} },
		"no slash":       func(c *ClientConfig) { c.Retry.Methods = []string{"shop.Orders/Get"} },
		"one attempt":    func(c *ClientConfig) { c.Retry.Methods, c.Retry.MaxAttempts = []string{"/a.B/"}, 1 },
		"many attempts":  func(c *ClientConfig) { c.Retry.Methods, c.Retry.MaxAttempts = []string{"/a.B/"}, 6 },
		"retry interval": func(c *ClientConfig) { c.Retry.Methods, c.Retry.InitialInterval = []string{"/a.B/"}, time.Hour },
		"breaker":        func(c *ClientConfig) { c.Breaker.FailureThreshold, c.Breaker.OpenTimeout = 1, 0 },
	} {
		cfg := DefaultClientConfig()
		cfg.Target = "orders:50051"
		if err := cfg.Validate(); err != nil {
			t.Fatal(err)
		}
		change(&cfg)
		if cfg.Validate() == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// useConfig makes one client the config of the process.
func useConfig(t testing.TB) {
	t.Helper()
	c, err := config.New(config.WithOverrides(map[string]any{"clients": map[string]any{"grpc": map[string]any{
		"orders": map[string]any{"target": "orders:50051", "insecure": true, "retry": map[string]any{"methods": []any{"/shop.Orders/Get"}}},
	}}}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(config.ReplaceCfg(c))
}

func TestModuleReadsConfig(t *testing.T) {
	useConfig(t)
	if _, err := GetClient("orders"); !errors.Is(err, ErrClientNotReady) {
		t.Errorf("before Init: %v, want ErrClientNotReady", err)
	}
	m := Module()
	if err := m.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Stop(context.Background()) })
	if conn, err := GetClient("orders"); err != nil || !strings.HasSuffix(conn.Target(), "orders:50051") {
		t.Errorf("GetClient = %v", err)
	}
	if _, err := GetClient("other"); !errors.Is(err, ErrClientNotFound) {
		t.Errorf("other: %v, want ErrClientNotFound", err)
	}
}

func TestModuleContract(t *testing.T) {
	useConfig(t)
	chassistest.RunModuleContract(t, func(testing.TB) app.Module {
		return clients.New[*grpc.ClientConn](section, "client", opener{})
	})
}
