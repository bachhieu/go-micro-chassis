package httpserver

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bachhieu/go-micro-chassis/logger"
)

// BenchmarkMiddleware is the cost of a request outside its handler: request
// ID, tracing, access log and recovery. BenchmarkHandler is the same handler
// alone; the difference is the overhead.
func BenchmarkMiddleware(b *testing.B) {
	prev := slog.Default()
	logger.SetDefault(slog.New(slog.NewJSONHandler(io.Discard, nil)))
	b.Cleanup(func() { logger.SetDefault(prev) })

	s := New(http.HandlerFunc(noContent), WithConfig(DefaultConfig()))
	if err := s.Init(context.Background()); err != nil {
		b.Fatal(err)
	}
	benchmarkHandler(b, s.srv.Handler)
}

func BenchmarkHandler(b *testing.B) { benchmarkHandler(b, http.HandlerFunc(noContent)) }

func noContent(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }

func benchmarkHandler(b *testing.B, h http.Handler) {
	b.Helper()
	req := httptest.NewRequestWithContext(b.Context(), http.MethodGet, "/orders/1", nil)
	b.ReportAllocs()
	for b.Loop() {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNoContent {
			b.Fatalf("status = %d", rec.Code)
		}
	}
}
