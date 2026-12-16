//go:build integration

package observability_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bachhieu/go-micro-chassis/admin"
	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/logger"
	"github.com/bachhieu/go-micro-chassis/observability"
	httpserver "github.com/bachhieu/go-micro-chassis/transport/http"
)

// Integration tests run against the containers of compose.yaml: make
// dev-up, then make test-integration. The tracing test is skipped when
// CHASSIS_TEST_OTLP_ENDPOINT or CHASSIS_TEST_JAEGER_URL is empty.
//
// Both tests set the global OpenTelemetry providers: they do not run in
// parallel.

// transport is the shape of the chassis transports (http, admin).
type transport interface {
	Name() string
	Init(ctx context.Context) error
	Serve(ctx context.Context, ready func()) error
	Shutdown(ctx context.Context) error
}

// transportModule runs a transport as an app module, as chassis.New does.
type transportModule struct{ transport }

func (transportModule) Category() string               { return "transport" }
func (transportModule) Validate(context.Context) error { return nil }
func (transportModule) Check(context.Context) error    { return nil }

func (m transportModule) Start(ctx context.Context, ready func()) error {
	return m.Serve(ctx, ready) //nolint:wrapcheck // test adapter
}

func (m transportModule) Stop(ctx context.Context) error {
	return m.Shutdown(ctx) //nolint:wrapcheck // test adapter
}

func randomHex(t *testing.T, n int) string {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

func get(t *testing.T, url string, header http.Header) (int, string) {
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
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(body)
}

// ordersAPI is a one-route API server on a free loopback port.
func ordersAPI() *httpserver.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /orders/{id}", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, r.PathValue("id"))
	})
	return httpserver.New(mux, httpserver.WithName("api"), httpserver.WithAddr("127.0.0.1:0"), httpserver.WithLogger(logger.Nop()))
}

// jaegerTrace is the part of the Jaeger query API answer the test reads.
type jaegerTrace struct {
	Data []struct {
		Spans []struct {
			SpanID     string `json:"spanID"`
			ProcessID  string `json:"processID"`
			References []struct {
				RefType string `json:"refType"`
				SpanID  string `json:"spanID"`
			} `json:"references"`
			Tags []struct {
				Key   string `json:"key"`
				Value any    `json:"value"`
			} `json:"tags"`
		} `json:"spans"`
		Processes map[string]struct {
			ServiceName string `json:"serviceName"`
		} `json:"processes"`
	} `json:"data"`
}

// findTrace asks Jaeger for the trace until it has a span or the deadline
// passes: the collector indexes spans asynchronously.
func findTrace(t *testing.T, jaegerURL, traceID string) jaegerTrace {
	t.Helper()
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	deadline := time.After(15 * time.Second)
	for {
		code, body := get(t, jaegerURL+"/api/traces/"+traceID, nil)
		if code == http.StatusOK {
			var tr jaegerTrace
			if err := json.Unmarshal([]byte(body), &tr); err != nil {
				t.Fatalf("decode trace: %v", err)
			}
			if len(tr.Data) > 0 && len(tr.Data[0].Spans) > 0 {
				return tr
			}
		}
		select {
		case <-tick.C:
		case <-deadline:
			t.Fatalf("trace %s not in Jaeger after 15s (last answer %d)", traceID, code)
		}
	}
}

func TestIntegrationTracesReachTheCollector(t *testing.T) {
	endpoint, jaegerURL := os.Getenv("CHASSIS_TEST_OTLP_ENDPOINT"), os.Getenv("CHASSIS_TEST_JAEGER_URL")
	if endpoint == "" || jaegerURL == "" {
		t.Skip("CHASSIS_TEST_OTLP_ENDPOINT or CHASSIS_TEST_JAEGER_URL not set; run make dev-up and make test-integration")
	}
	service := "chassis-it-" + randomHex(t, 4)
	obs := observability.New(observability.WithConfig(observability.Config{
		Tracing: observability.TracingConfig{Enabled: true, Protocol: "grpc", Endpoint: endpoint, SamplingRatio: 1},
	}))
	api := ordersAPI()
	a := app.New(app.WithName(service))
	if err := a.Register(obs, transportModule{api}); err != nil {
		t.Fatal(err)
	}
	stop := chassistest.Start(t, a)

	// The caller's trace: the server span must join it as a child.
	traceID, parentID := randomHex(t, 16), randomHex(t, 8)
	header := http.Header{"Traceparent": {"00-" + traceID + "-" + parentID + "-01"}}
	if code, body := get(t, "http://"+api.Addr()+"/orders/42", header); code != http.StatusOK || body != "42" {
		t.Fatalf("GET /orders/42 = %d %q", code, body)
	}
	// Stop flushes the batched spans: no export interval to wait for.
	if err := stop(); err != nil {
		t.Fatal(err)
	}

	tr := findTrace(t, jaegerURL, traceID)
	spans := tr.Data[0].Spans
	if len(spans) != 1 {
		t.Fatalf("got %d spans, want the server span only", len(spans))
	}
	span := spans[0]
	if got := tr.Data[0].Processes[span.ProcessID].ServiceName; got != service {
		t.Errorf("service.name = %q, want %q", got, service)
	}
	if len(span.References) != 1 || span.References[0].RefType != "CHILD_OF" || span.References[0].SpanID != parentID {
		t.Errorf("references = %+v, want CHILD_OF %s", span.References, parentID)
	}
	status := false
	for _, tag := range span.Tags {
		if tag.Key == "http.response.status_code" {
			status = tag.Value == float64(http.StatusOK)
		}
	}
	if !status {
		t.Errorf("span has no http.response.status_code 200: %+v", span.Tags)
	}
}

func TestIntegrationMetricsThroughAdmin(t *testing.T) {
	service := "chassis-it-" + randomHex(t, 4)
	obs := observability.New()
	api := ordersAPI()
	a := app.New(app.WithName(service))
	adm := admin.New(a,
		admin.WithHandler("GET /metrics", obs.Handler()),
		admin.WithConfig(admin.Config{Addr: "127.0.0.1:0"}),
		admin.WithLogger(logger.Nop()),
	)
	// The main transport (api) last: it starts last and stops first.
	if err := a.Register(obs, transportModule{adm}, transportModule{api}); err != nil {
		t.Fatal(err)
	}
	stop := chassistest.Start(t, a)
	t.Cleanup(func() {
		if err := stop(); err != nil {
			t.Error(err)
		}
	})

	if code, _ := get(t, "http://"+api.Addr()+"/orders/7", nil); code != http.StatusOK {
		t.Fatalf("GET /orders/7 = %d", code)
	}
	code, body := get(t, "http://"+adm.Addr()+"/metrics", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /metrics = %d", code)
	}
	for _, want := range []string{
		`chassis_module_up{`,
		`module="api"`,
		`module="admin"`,
		`http_server_request_duration_seconds_count{`,
		`http_route="/orders/{id}"`,
		`target_info{`,
		`service_name="` + service + `"`,
		`go_goroutines `,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics miss %q", want)
		}
	}
	if code, _ := get(t, "http://"+adm.Addr()+"/readyz", nil); code != http.StatusOK {
		t.Errorf("GET /readyz = %d, want 200", code)
	}
}
