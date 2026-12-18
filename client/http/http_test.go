package httpclient

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/contract"
	"github.com/bachhieu/go-micro-chassis/internal/clients"
	"github.com/bachhieu/go-micro-chassis/logger"
	"github.com/bachhieu/go-micro-chassis/resilience/circuitbreaker"
	"github.com/bachhieu/go-micro-chassis/resilience/retry"
)

func TestMain(m *testing.M) {
	logger.SetDefault(slog.New(slog.DiscardHandler))
	chassistest.VerifyTestMain(m)
}

// serve returns a client of a server that answers with h.
func serve(t *testing.T, cfg ClientConfig, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	cfg.BaseURL = srv.URL + "/api/"
	c, err := New("payment", cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func answer(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

type payment struct {
	ID     int `json:"id"`
	Amount int `json:"amount"`
}

func TestCallsContractService(t *testing.T) {
	t.Parallel()
	c := serve(t, DefaultClientConfig(), func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(RequestIDHeader) != "abc" {
			t.Errorf("request ID = %q, want abc", r.Header.Get(RequestIDHeader))
		}
		body, _ := io.ReadAll(r.Body)
		switch r.Method + " " + r.URL.RequestURI() {
		case "GET /api/payments/1?full=1":
			answer(w, http.StatusOK, `{"code":0,"message":"success","data":{"id":1,"amount":5}}`)
		case "GET /api/payments":
			answer(w, http.StatusOK, `{"code":0,"message":"success","data":[{"id":1}],"paging":{"page":2,"page_size":1,"total":9}}`)
		case "POST /api/payments":
			if string(body) != `{"id":0,"amount":7}` || r.Header.Get("Content-Type") != "application/json" || r.Header.Get("X-Shop") != "hn" {
				t.Errorf("POST got %s with %v", body, r.Header)
			}
			answer(w, http.StatusCreated, `{"code":0,"message":"success","data":{"id":2,"amount":7}}`)
		case "DELETE /api/payments/1":
			w.WriteHeader(http.StatusNoContent)
		default:
			answer(w, http.StatusNotFound, `{"code":404001,"message":"payment not found"}`)
		}
	})
	ctx, _ := contract.Ensure(context.Background(), "abc")

	var p payment
	if err := c.Get(ctx, "/payments/1?full=1", &p); err != nil || p != (payment{ID: 1, Amount: 5}) {
		t.Errorf("Get = %+v, %v", p, err)
	}
	var list []payment
	var page contract.Page
	if err := c.Get(ctx, "/payments", &contract.Response{Data: &list, Paging: &page}); err != nil || len(list) != 1 || page.Total != 9 {
		t.Errorf("list = %+v, page %+v, %v", list, page, err)
	}
	if err := c.Post(ctx, "/payments", payment{Amount: 7}, &p, WithHeader("X-Shop", "hn")); err != nil || p.ID != 2 {
		t.Errorf("Post = %+v, %v", p, err)
	}
	if err := c.Delete(ctx, "/payments/1", nil); err != nil {
		t.Errorf("Delete = %v", err)
	}
	err := c.Get(ctx, "/payments/9?token=hidden", &p)
	var e *Error
	if !errors.As(err, &e) || e.Code != 404001 || StatusOf(err) != http.StatusNotFound {
		t.Fatalf("Get of a missing one = %v", err)
	}
	if want := "payment: GET /api/payments/9: status 404: 404001 payment not found"; err.Error() != want {
		t.Errorf("error = %q, want %q", err, want)
	}
	if contract.From(err).Kind() != contract.KindInternal {
		t.Error("the error of the other service reaches the caller of this one")
	}
	if err := c.Get(ctx, "payments", nil); err == nil {
		t.Error("a path without / was accepted")
	}
}

func TestUnreadableAnswers(t *testing.T) {
	t.Parallel()
	cfg := DefaultClientConfig()
	cfg.MaxResponseBytes = 30
	c := serve(t, cfg, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/html":
			answer(w, http.StatusOK, `<html>`)
		case "/api/large":
			answer(w, http.StatusOK, strings.Repeat(" ", 31))
		case "/api/code":
			answer(w, http.StatusOK, `{"code":500001}`)
		default:
			answer(w, http.StatusBadGateway, `<html>bad gateway`)
		}
	})
	ctx := context.Background()
	if err := c.Get(ctx, "/html", nil); err == nil || StatusOf(err) != 0 {
		t.Errorf("html = %v", err)
	}
	if err := c.Get(ctx, "/large", nil); !errors.Is(err, ErrResponseTooLarge) {
		t.Errorf("large = %v, want ErrResponseTooLarge", err)
	}
	if err := c.Get(ctx, "/code", nil); StatusOf(err) != http.StatusOK {
		t.Errorf("a code that is not 0 = %v, want an Error", err)
	}
	var e *Error
	if err := c.Get(ctx, "/proxy", nil); !errors.As(err, &e) || e.Status != http.StatusBadGateway || string(e.Body) != "<html>bad gateway" {
		t.Errorf("proxy error = %v", err)
	}
}

func TestFormatJSON(t *testing.T) {
	t.Parallel()
	cfg := DefaultClientConfig()
	cfg.Format = FormatJSON
	c := serve(t, cfg, func(w http.ResponseWriter, _ *http.Request) { answer(w, http.StatusOK, `{"id":3}`) })
	var p payment
	if err := c.Get(context.Background(), "/", &p); err != nil || p.ID != 3 {
		t.Errorf("Get = %+v, %v", p, err)
	}
}

func TestRetry(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		method string
		header string // Idempotency-Key
		status int
		want   int32 // tries
	}{
		{name: "get", method: http.MethodGet, status: http.StatusServiceUnavailable, want: 3},
		{name: "not for 500", method: http.MethodGet, status: http.StatusInternalServerError, want: 1},
		{name: "not for 404", method: http.MethodGet, status: http.StatusNotFound, want: 1},
		{name: "post", method: http.MethodPost, status: http.StatusServiceUnavailable, want: 1},
		{name: "post with a key", method: http.MethodPost, header: "k", status: http.StatusServiceUnavailable, want: 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var tries atomic.Int32
			cfg := DefaultClientConfig()
			cfg.Retry = retry.Policy{MaxAttempts: 3, InitialInterval: time.Millisecond, MaxInterval: time.Millisecond, Multiplier: 1}
			c := serve(t, cfg, func(w http.ResponseWriter, r *http.Request) {
				tries.Add(1)
				if b, _ := io.ReadAll(r.Body); r.Method == http.MethodPost && string(b) != `"in"` {
					t.Errorf("try %d got the body %q", tries.Load(), b)
				}
				answer(w, tt.status, `{}`)
			})
			var err error
			if tt.method == http.MethodGet {
				err = c.Get(context.Background(), "/", nil)
			} else {
				err = c.Post(context.Background(), "/", "in", nil, WithHeader("Idempotency-Key", tt.header))
			}
			if StatusOf(err) != tt.status || tries.Load() != tt.want {
				t.Errorf("%d tries, %v; want %d with status %d", tries.Load(), err, tt.want, tt.status)
			}
		})
	}
}

func TestTimeoutBoundsEachTry(t *testing.T) {
	t.Parallel()
	var tries atomic.Int32
	cfg := DefaultClientConfig()
	cfg.Timeout = 50 * time.Millisecond
	cfg.Retry.MaxAttempts, cfg.Retry.InitialInterval = 2, time.Millisecond
	c := serve(t, cfg, func(w http.ResponseWriter, r *http.Request) {
		if tries.Add(1) == 1 {
			<-r.Context().Done()
			return
		}
		answer(w, http.StatusOK, `{"code":0}`)
	})
	if err := c.Get(context.Background(), "/", nil); err != nil || tries.Load() != 2 {
		t.Errorf("Get = %v after %d tries, want a success at the second", err, tries.Load())
	}
	tries.Store(0)
	err := c.Post(context.Background(), "/", nil, nil)
	if contract.From(err).Kind() != contract.KindTimeout {
		t.Errorf("Post = %v, want a timeout", err)
	}
}

func TestBreakerOpens(t *testing.T) {
	t.Parallel()
	var tries atomic.Int32
	cfg := DefaultClientConfig()
	cfg.Breaker.FailureThreshold = 2
	c := serve(t, cfg, func(w http.ResponseWriter, _ *http.Request) {
		tries.Add(1)
		answer(w, http.StatusInternalServerError, `{"code":500000,"message":"internal"}`)
	})
	for range 2 {
		if err := c.Get(context.Background(), "/", nil); StatusOf(err) != http.StatusInternalServerError {
			t.Errorf("closed: %v, want the answer", err)
		}
	}
	if err := c.Get(context.Background(), "/", nil); !errors.Is(err, circuitbreaker.ErrOpen) || tries.Load() != 2 {
		t.Errorf("open: %v after %d requests, want ErrOpen after 2", err, tries.Load())
	}
}

// TestLog replaces the logger of the process: not parallel.
func TestLog(t *testing.T) {
	var logs bytes.Buffer
	prev := slog.Default()
	logger.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { logger.SetDefault(prev) })
	for _, access := range []bool{false, true} {
		logs.Reset()
		cfg := DefaultClientConfig()
		cfg.AccessLog = access
		c := serve(t, cfg, func(w http.ResponseWriter, _ *http.Request) { answer(w, http.StatusOK, `{}`) })
		if err := c.Get(context.Background(), "/orders?token=hidden", nil); err != nil {
			t.Fatal(err)
		}
		got := logs.String()
		if access != strings.Contains(got, "client=payment method=GET path=/api/orders status=200") || strings.Contains(got, "hidden") {
			t.Errorf("access_log %v: %q", access, got)
		}
	}
}

func TestUnreachableHidesQuery(t *testing.T) {
	t.Parallel()
	cfg := DefaultClientConfig()
	cfg.BaseURL = "http://127.0.0.1:1"
	c, err := New("payment", cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.Get(context.Background(), "/x?token=hidden", nil); err == nil || StatusOf(err) != 0 || strings.Contains(err.Error(), "hidden") {
		t.Errorf("Get = %v", err)
	}
}

func TestValidate(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*ClientConfig){
		"no base_url":  func(c *ClientConfig) { c.BaseURL = "" },
		"no scheme":    func(c *ClientConfig) { c.BaseURL = "payment:8080" },
		"user":         func(c *ClientConfig) { c.BaseURL = "http://u:p@payment" },
		"format":       func(c *ClientConfig) { c.Format = "xml" },
		"timeout":      func(c *ClientConfig) { c.Timeout = 0 },
		"max attempts": func(c *ClientConfig) { c.Retry.MaxAttempts = 0 },
		"breaker":      func(c *ClientConfig) { c.Breaker.FailureThreshold, c.Breaker.OpenTimeout = 1, 0 },
	} {
		cfg := DefaultClientConfig()
		cfg.BaseURL = "http://payment"
		if err := cfg.Validate(); err != nil {
			t.Fatal(err)
		}
		change(&cfg)
		if cfg.Validate() == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// useConfig makes a client of baseURL the config of the process.
func useConfig(t testing.TB, baseURL string) {
	t.Helper()
	c, err := config.New(config.WithOverrides(map[string]any{"clients": map[string]any{"http": map[string]any{
		"payment": map[string]any{"base_url": baseURL, "timeout": "3s", "retry": map[string]any{"max_attempts": 2},
			"breaker": map[string]any{"failure_threshold": 9}},
	}}}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(config.ReplaceCfg(c))
}

func TestModuleReadsConfig(t *testing.T) {
	useConfig(t, "http://payment:8080")
	if _, err := GetClient("payment"); !errors.Is(err, ErrClientNotReady) {
		t.Errorf("before Init: %v, want ErrClientNotReady", err)
	}
	m := Module()
	if err := m.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Stop(context.Background()) })
	c, err := GetClient("payment")
	if err != nil {
		t.Fatal(err)
	}
	if c.cfg.Timeout != 3*time.Second || c.cfg.Retry.MaxAttempts != 2 || c.cfg.Retry.Multiplier != 2 || c.breaker == nil || c.cfg.Breaker.FailureThreshold != 9 || c.cfg.Breaker.OpenTimeout != 30*time.Second {
		t.Errorf("config = %+v", c.cfg)
	}
	if _, err := GetClient("other"); !errors.Is(err, ErrClientNotFound) {
		t.Errorf("other: %v, want ErrClientNotFound", err)
	}
}

func TestModuleContract(t *testing.T) {
	useConfig(t, "http://payment:8080")
	chassistest.RunModuleContract(t, func(testing.TB) app.Module {
		return clients.New[*Client](section, "client", opener{})
	})
}

// TestSpanIsNamedAfterService replaces the global tracer provider: not parallel.
func TestSpanIsNamedAfterService(t *testing.T) {
	spans := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans))
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	t.Cleanup(func() {
		otel.SetTracerProvider(prev)
		_ = tp.Shutdown(context.Background())
	})

	c := serve(t, DefaultClientConfig(), func(w http.ResponseWriter, _ *http.Request) { answer(w, http.StatusOK, `{}`) })
	if err := c.Get(context.Background(), "/orders/7", nil); err != nil {
		t.Fatal(err)
	}
	ended := spans.Ended()
	if len(ended) != 1 {
		t.Fatalf("got %d spans, want 1", len(ended))
	}
	if got := ended[0].Name(); got != "GET payment" {
		t.Errorf("span name = %q, want %q", got, "GET payment")
	}
}
