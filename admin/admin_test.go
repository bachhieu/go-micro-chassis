package admin_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/bachhieu/go-micro-chassis/admin"
	"github.com/bachhieu/go-micro-chassis/app/health"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/logger"
)

func TestMain(m *testing.M) { chassistest.VerifyTestMain(m) }

// prober answers the probes with fixed values.
type prober struct{ ok bool }

func (p prober) Live() bool    { return p.ok }
func (p prober) Started() bool { return p.ok }
func (p prober) Health(context.Context) health.Report {
	status := health.StatusHealthy
	if !p.ok {
		status = health.StatusUnhealthy
	}
	return health.Report{Status: status}
}

// serve starts s on a free localhost port and returns its base URL.
func serve(t *testing.T, s *admin.Server) string {
	t.Helper()
	if err := s.Init(context.Background()); err != nil {
		t.Fatalf("Init: %v", err)
	}
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- s.Serve(context.Background(), func() { close(ready) }) }()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("Serve: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Shutdown(context.Background()); err != nil {
			t.Errorf("Shutdown: %v", err)
		}
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
	})
	return "http://" + s.Addr()
}

func get(t *testing.T, url string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func TestEndpoints(t *testing.T) {
	t.Parallel()

	metrics := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "chassis_module_up 1\n") })
	s := admin.New(prober{ok: true},
		admin.WithConfig(admin.Config{Addr: "127.0.0.1:0"}),
		admin.WithHandler("GET /metrics", metrics),
		admin.WithLogger(logger.Nop()))
	base := serve(t, s)

	tests := []struct {
		name, path string
		wantCode   int
		wantBody   string
	}{
		{name: "liveness", path: "/healthz", wantCode: 200, wantBody: "ok"},
		{name: "startup", path: "/startupz", wantCode: 200, wantBody: "ok"},
		{name: "readiness", path: "/readyz", wantCode: 200, wantBody: `"status"`},
		{name: "extra handler", path: "/metrics", wantCode: 200, wantBody: "chassis_module_up 1"},
		{name: "pprof off by default", path: "/debug/pprof/", wantCode: 404},
		{name: "unknown path", path: "/nope", wantCode: 404},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, body := get(t, base+tt.path)
			if code != tt.wantCode || !strings.Contains(body, tt.wantBody) {
				t.Errorf("GET %s = %d %q, want %d containing %q", tt.path, code, body, tt.wantCode, tt.wantBody)
			}
		})
	}

	code, body := get(t, base+"/buildinfo")
	var info map[string]any
	if err := json.Unmarshal([]byte(body), &info); code != 200 || err != nil || info["go_version"] == "" {
		t.Errorf("GET /buildinfo = %d %q, want JSON with go_version", code, body)
	}
}

func TestUnhealthyProbes(t *testing.T) {
	t.Parallel()

	s := admin.New(prober{ok: false}, admin.WithConfig(admin.Config{Addr: "127.0.0.1:0"}), admin.WithLogger(logger.Nop()))
	base := serve(t, s)
	for _, path := range []string{"/healthz", "/startupz", "/readyz"} {
		if code, _ := get(t, base+path); code != http.StatusServiceUnavailable {
			t.Errorf("GET %s = %d, want 503", path, code)
		}
	}
}

func TestPprof(t *testing.T) {
	t.Parallel()

	s := admin.New(prober{ok: true}, admin.WithConfig(admin.Config{Addr: "127.0.0.1:0", Pprof: true}), admin.WithLogger(logger.Nop()))
	base := serve(t, s)
	if code, body := get(t, base+"/debug/pprof/"); code != 200 || !strings.Contains(body, "goroutine") {
		t.Errorf("GET /debug/pprof/ = %d, want the pprof index", code)
	}
}

func TestDefaultAddrIsLocalhost(t *testing.T) {
	t.Parallel()

	s := admin.New(prober{ok: true}, admin.WithConfig(admin.Config{}), admin.WithLogger(logger.Nop()))
	if err := s.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := s.ListenAddr(); got != admin.DefaultAddr || !strings.HasPrefix(got, "127.0.0.1:") {
		t.Errorf("ListenAddr = %q, want %q", got, admin.DefaultAddr)
	}
}
