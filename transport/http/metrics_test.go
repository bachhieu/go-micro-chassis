package httpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"

	"github.com/bachhieu/go-micro-chassis/chassistest"
)

// The http.route label is the route template, never the raw path: one
// series per route, not per order ID (docs/metrics.md).
// It sets the global meter provider: not parallel.
func TestRequestMetricsUseRouteTemplate(t *testing.T) {
	m := chassistest.NewMetrics(t)
	prev := otel.GetMeterProvider()
	otel.SetMeterProvider(m.Provider)
	t.Cleanup(func() { otel.SetMeterProvider(prev) })

	mux := http.NewServeMux()
	mux.HandleFunc("GET /orders/{id}", func(http.ResponseWriter, *http.Request) {})
	h := New(mux, WithConfig(Config{})).routes()
	for _, path := range []string{"/orders/41", "/orders/42"} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(context.Background(), http.MethodGet, path, nil))
	}

	v, ok := m.Value(t, "http.server.request.duration",
		attribute.String("http.request.method", "GET"),
		attribute.Int("http.response.status_code", 200),
		attribute.String("http.route", "/orders/{id}"),
		attribute.String("network.protocol.name", "http"),
		attribute.String("network.protocol.version", "1.1"),
		attribute.String("url.scheme", "http"))
	if !ok || v != 2 {
		t.Fatalf("requests on route /orders/{id} = %v (found %v), want both in one series", v, ok)
	}
}
