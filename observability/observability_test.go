package observability_test

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/logger"
	"github.com/bachhieu/go-micro-chassis/observability"
	"github.com/bachhieu/go-micro-chassis/worker"
)

func TestMain(m *testing.M) { chassistest.VerifyTestMain(m) }

func scrape(t *testing.T, h http.Handler) string {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /metrics = %d", rec.Code)
	}
	return rec.Body.String()
}

// TestExportsChassisMetrics sets the global meter provider: it is the only
// test of the package that does.
func TestExportsChassisMetrics(t *testing.T) {
	obs := observability.New()
	pool := worker.New("emails", worker.WithConfig(worker.Config{Size: 1, QueueSize: 1, Drain: true}), worker.WithLogger(logger.Nop()))
	a := app.New(app.WithName("orders"), app.WithLogger(logger.Nop()), app.WithBanner(false))
	_ = a.Register(obs, chassistest.NewFakeModule("db"), pool)
	stop := chassistest.Start(t, a)

	// One worker: the second task starts only once the first is recorded,
	// and it holds the worker until the scrape is done.
	_ = pool.Submit(context.Background(), func(context.Context) error { return nil })
	started, release := make(chan struct{}), make(chan struct{})
	_ = pool.Submit(context.Background(), func(context.Context) error { close(started); <-release; return nil })
	<-started
	body := scrape(t, obs.Handler()) // while running: Stop shuts the exporter
	close(release)
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`chassis_module_up{`,
		`chassis_worker_tasks_total{`,
		`pool="emails",result="ok"} 1`,
		`chassis_worker_task_duration_seconds_count{`,
		`target_info{`,
		`service_name="orders"`,
		"go_goroutines ",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics miss %q", want)
		}
	}
}

func TestModuleUpWhileRunning(t *testing.T) {
	t.Parallel()

	obs := observability.New(observability.WithoutGlobal())
	a := app.New(app.WithLogger(logger.Nop()), app.WithBanner(false))
	_ = a.Register(obs)
	stop := chassistest.Start(t, a)
	defer func() { _ = stop() }()

	// Without the global provider, the app needs the SDK provider itself;
	// it exists only after Init, so build a second app on it.
	b := app.New(app.WithLogger(logger.Nop()), app.WithBanner(false), app.WithMeterProvider(obs.MeterProvider()))
	_ = b.Register(chassistest.NewFakeModule("db"))
	stopB := chassistest.Start(t, b)
	defer func() { _ = stopB() }()

	body := scrape(t, obs.Handler())
	if !strings.Contains(body, `chassis_module_up{`) || !strings.Contains(body, `module="db"`) {
		t.Errorf("metrics miss chassis_module_up for db:\n%s", body)
	}
	if !strings.Contains(body, "chassis_degraded_modules{") {
		t.Errorf("metrics miss chassis_degraded_modules")
	}
}

func TestTracingConfig(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		tracing observability.TracingConfig
		wantTP  bool
	}{
		{name: "off by default", tracing: observability.DefaultConfig().Tracing},
		{name: "grpc", tracing: observability.TracingConfig{Enabled: true, Protocol: "grpc", Endpoint: "http://127.0.0.1:4317", SamplingRatio: 0.5}, wantTP: true},
		{name: "http", tracing: observability.TracingConfig{Enabled: true, Protocol: "http", Endpoint: "http://127.0.0.1:4318", SamplingRatio: 1}, wantTP: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			obs := observability.New(observability.WithoutGlobal(), observability.WithConfig(observability.Config{Tracing: tt.tracing}))
			if err := obs.Init(context.Background()); err != nil {
				t.Fatalf("Init: %v", err) // the exporter connects lazily: no collector needed
			}
			if got := obs.TracerProvider() != nil; got != tt.wantTP {
				t.Errorf("TracerProvider set = %v, want %v", got, tt.wantTP)
			}
			if err := obs.Stop(context.Background()); err != nil {
				t.Errorf("Stop: %v", err)
			}
		})
	}
}

func TestLogsConfig(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		logs   observability.LogsConfig
		wantLP bool
	}{
		{name: "off by default", logs: observability.DefaultConfig().Logs},
		{name: "grpc", logs: observability.LogsConfig{Enabled: true, Protocol: "grpc", Endpoint: "http://127.0.0.1:4317"}, wantLP: true},
		{name: "http", logs: observability.LogsConfig{Enabled: true, Protocol: "http", Endpoint: "http://127.0.0.1:4318"}, wantLP: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := observability.DefaultConfig()
			cfg.Logs = tt.logs
			obs := observability.New(observability.WithoutGlobal(), observability.WithConfig(cfg))
			before := slog.Default()
			if err := obs.Init(context.Background()); err != nil {
				t.Fatalf("Init: %v", err) // the exporter connects lazily: no collector needed
			}
			if got := obs.LoggerProvider() != nil; got != tt.wantLP {
				t.Errorf("LoggerProvider set = %v, want %v", got, tt.wantLP)
			}
			if slog.Default() != before {
				t.Error("WithoutGlobal replaced slog.Default")
			}
			if err := obs.Stop(context.Background()); err != nil {
				t.Errorf("Stop: %v", err)
			}
		})
	}
}

func TestMetricsArePushedOverOTLP(t *testing.T) {
	t.Parallel()

	got := make(chan string, 16)
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got <- r.URL.Path
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(http.StatusOK) // an empty body is an empty ExportMetricsServiceResponse
	}))
	t.Cleanup(collector.Close)

	cfg := observability.DefaultConfig()
	cfg.Metrics.Enabled, cfg.Metrics.Protocol, cfg.Metrics.Endpoint = true, "http", collector.URL
	obs := observability.New(observability.WithoutGlobal(), observability.WithConfig(cfg))
	if err := obs.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	counter, err := obs.MeterProvider().Meter("test").Int64Counter("test.pushed")
	if err != nil {
		t.Fatal(err)
	}
	counter.Add(context.Background(), 1)
	// Stop pushes what the interval (30s) has not pushed yet.
	if err := obs.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	select {
	case path := <-got:
		if path != "/v1/metrics" {
			t.Errorf("pushed to %q, want /v1/metrics", path)
		}
	default:
		t.Fatal("no metrics pushed on Stop")
	}
}

func TestCardinalityLimitFoldsExtraSeries(t *testing.T) {
	t.Parallel()

	cfg := observability.DefaultConfig()
	cfg.Metrics.CardinalityLimit = 3
	obs := observability.New(observability.WithoutGlobal(), observability.WithConfig(cfg))
	if err := obs.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = obs.Stop(context.Background()) })

	counter, err := obs.MeterProvider().Meter("test").Int64Counter("test.requests")
	if err != nil {
		t.Fatal(err)
	}
	for i := range 10 {
		counter.Add(context.Background(), 1, metric.WithAttributes(attribute.Int("user", i)))
	}

	body := scrape(t, obs.Handler())
	if got := strings.Count(body, "test_requests_total{"); got != 3 {
		t.Errorf("test_requests_total has %d series, want the limit, 3:\n%s", got, body)
	}
	if !strings.Contains(body, `otel_metric_overflow="true"`) {
		t.Errorf("no overflow series:\n%s", body)
	}
}
