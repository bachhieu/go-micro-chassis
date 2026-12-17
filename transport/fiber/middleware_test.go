package fiberserver

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	oteltrace "go.opentelemetry.io/otel/trace"

	"github.com/bachhieu/go-micro-chassis/contract"
)

func TestRequestID(t *testing.T) {
	_, url := start(t, nil, func(r *fiber.App) {
		r.Get("/", func(c fiber.Ctx) error { return c.SendString(contract.RequestIDFrom(c.Context())) })
	})

	_, header, body := get(t, url+"/", http.Header{"X-Request-Id": {"abc"}})
	if body != "abc" || header.Get(RequestIDHeader) != "abc" {
		t.Errorf("handler saw %q, response has %q, want abc", body, header.Get(RequestIDHeader))
	}
	_, header, body = get(t, url+"/", nil)
	if len(body) != 32 || header.Get(RequestIDHeader) != body {
		t.Errorf("handler saw %q, response has %q, want the same 32 hex chars", body, header.Get(RequestIDHeader))
	}
}

// A task started by a handler keeps its context after the response.
func TestRequestIDOutlivesRequest(t *testing.T) {
	contexts := make(chan context.Context, 10)
	_, url := start(t, nil, func(r *fiber.App) {
		r.Get("/", func(c fiber.Ctx) error {
			contexts <- c.Context()
			return nil
		})
	})

	get(t, url+"/", http.Header{"X-Request-Id": {"AAAAAAAA"}})
	first := <-contexts
	for range 5 {
		get(t, url+"/", http.Header{"X-Request-Id": {"BBBBBBBB"}})
	}
	if id := contract.RequestIDFrom(first); id != "AAAAAAAA" {
		t.Errorf("request ID of the first request = %q after other requests, want AAAAAAAA", id)
	}
}

func TestRecoverAndAccessLog(t *testing.T) {
	logs := recordLogs(t)
	_, url := start(t, nil, func(r *fiber.App) {
		r.Get("/panic", func(fiber.Ctx) error { panic("boom") })
		r.Get("/hello", func(c fiber.Ctx) error { return c.SendString("hello") })
	})

	status, _, body := get(t, url+"/panic", nil)
	if status != http.StatusInternalServerError || strings.Contains(body, "boom") {
		t.Errorf("panic = %d %q, want 500 without the panic value", status, body)
	}
	get(t, url+"/hello?token=secret", nil)
	get(t, url+"/healthz", nil)

	out := logs.String()
	for _, want := range []string{"http handler panic", "panic=boom", "path=/panic status=500", "path=/hello status=200 bytes=5"} {
		if !strings.Contains(out, want) {
			t.Errorf("log misses %q:\n%s", want, out)
		}
	}
	for _, not := range []string{"token", "/healthz"} {
		if strings.Contains(out, not) {
			t.Errorf("log has %q:\n%s", not, out)
		}
	}
}

func TestAccessLogOff(t *testing.T) {
	logs := recordLogs(t)
	_, url := start(t, map[string]any{"access_log": false}, func(r *fiber.App) {
		r.Get("/hello", func(c fiber.Ctx) error { return c.SendString("hello") })
		r.Get("/fail", func(fiber.Ctx) error { return errors.New("db down") })
	})

	if status, _, body := get(t, url+"/hello", nil); status != http.StatusOK || body != "hello" {
		t.Errorf("hello = %d %q", status, body)
	}
	if status, _, _ := get(t, url+"/fail", nil); status != http.StatusInternalServerError {
		t.Errorf("fail = %d, want 500", status)
	}
	out := logs.String()
	if strings.Contains(out, `msg="http request"`) {
		t.Errorf("access log is on:\n%s", out)
	}
	if n := strings.Count(out, "db down"); n != 1 {
		t.Errorf("the error is logged %d times, want 1:\n%s", n, out)
	}
}

func TestSlowRequestIsLogged(t *testing.T) {
	logs := recordLogs(t)
	_, url := start(t, map[string]any{"access_log": false, "slow_threshold": "200ms"}, func(r *fiber.App) {
		r.Get("/fast", func(c fiber.Ctx) error { return c.SendString("ok") })
		r.Get("/slow", func(c fiber.Ctx) error {
			time.Sleep(200 * time.Millisecond)
			return c.SendString("ok")
		})
	})
	get(t, url+"/fast", nil)
	get(t, url+"/slow", nil)

	out := logs.String()
	if strings.Contains(out, "/fast") || !strings.Contains(out, "level=WARN") || !strings.Contains(out, "path=/slow") {
		t.Errorf("want only the slow request:\n%s", out)
	}
}

func TestStreamIsNotHeldBack(t *testing.T) {
	logs := recordLogs(t)
	streaming := make(chan struct{})
	release := sync.OnceFunc(func() { close(streaming) })
	_, url := start(t, nil, func(r *fiber.App) {
		r.Get("/events", func(c fiber.Ctx) error {
			return c.SendStreamWriter(func(w *bufio.Writer) {
				_, _ = w.WriteString("first\n")
				_ = w.Flush()
				<-streaming
				_, _ = w.WriteString("second\n")
			})
		})
		r.Get("/file", func(c fiber.Ctx) error { return c.SendStream(strings.NewReader("12345"), 5) })
	})

	t.Cleanup(release) // before the server stops, which waits for the stream

	// The stream is still open: do would time out if it were read whole.
	resp := do(t, http.MethodGet, url+"/events", nil)
	defer resp.Body.Close()
	body := bufio.NewReader(resp.Body)
	if line, err := body.ReadString('\n'); line != "first\n" {
		t.Errorf("first event = %q, %v", line, err)
	}
	release()
	if rest, err := io.ReadAll(body); string(rest) != "second\n" {
		t.Errorf("rest = %q, %v", rest, err)
	}
	if _, _, got := get(t, url+"/file", nil); got != "12345" {
		t.Errorf("file = %q", got)
	}

	out := logs.String()
	for _, want := range []string{"path=/events status=200 bytes=-1", "path=/file status=200 bytes=5"} {
		if !strings.Contains(out, want) {
			t.Errorf("log misses %q:\n%s", want, out)
		}
	}
}

func TestCORS(t *testing.T) {
	const site = "https://admin.example.com"
	_, url := start(t, map[string]any{"cors": map[string]any{"allow_origins": []string{site}}}, nil)

	resp := do(t, http.MethodOptions, url+"/missing", http.Header{"Origin": {site}, "Access-Control-Request-Method": {"GET"}})
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent || resp.Header.Get("Access-Control-Allow-Origin") != site || resp.Header.Get("Access-Control-Allow-Methods") == "" {
		t.Errorf("preflight = %d %v", resp.StatusCode, resp.Header)
	}
	// The browser must be able to read errors too.
	status, header, _ := get(t, url+"/missing", http.Header{"Origin": {site}})
	if status != http.StatusNotFound || header.Get("Access-Control-Allow-Origin") != site {
		t.Errorf("error = %d %v", status, header)
	}
	if _, header, _ := get(t, url+"/missing", http.Header{"Origin": {"https://evil.example.com"}}); header.Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("another origin is allowed: %v", header)
	}
}

func TestTracing(t *testing.T) {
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
	_, url := start(t, nil, func(r *fiber.App) {
		r.Get("/", func(c fiber.Ctx) error {
			return c.SendString(oteltrace.SpanContextFromContext(c.Context()).TraceID().String())
		})
	})

	const traceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	if _, _, got := get(t, url+"/", http.Header{"Traceparent": {"00-" + traceID + "-00f067aa0ba902b7-01"}}); got != traceID {
		t.Errorf("handler saw trace %s, want the incoming one", got)
	}
	get(t, url+"/healthz", nil) // not traced
	if ended := spans.Ended(); len(ended) != 1 || ended[0].SpanContext().TraceID().String() != traceID {
		t.Errorf("%d spans, want 1 in trace %s", len(ended), traceID)
	}
}
