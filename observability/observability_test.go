package observability_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
	t.Skip("TODO: not run yet, see docs/TODO.md")
	obs := observability.New()
	pool := worker.New("emails", worker.WithConfig(worker.Config{Size: 1, QueueSize: 1, Drain: true}), worker.WithLogger(logger.Nop()))
	a := app.New(app.WithName("orders"), app.WithLogger(logger.Nop()), app.WithBanner(false))
	_ = a.Register(obs, chassistest.NewFakeModule("db"), pool)
	stop := chassistest.Start(t, a)

	done := make(chan struct{})
	_ = pool.Submit(context.Background(), func(context.Context) error { close(done); return nil })
	<-done
	if err := stop(); err != nil { // drains the pool: its counter is final
		t.Fatal(err)
	}
	// The app is stopped, so chassis_module_up is gone; scrape a running
	// one below.
	body := scrape(t, obs.Handler())
	for _, want := range []string{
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
	t.Skip("TODO: not run yet, see docs/TODO.md")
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
