package fiberserver

import (
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gofiber/fiber/v3"

	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/idempotency"
)

func TestIdempotency(t *testing.T) {
	var runs atomic.Int32
	create := func(c fiber.Ctx) error {
		n := runs.Add(1)
		switch string(c.Body()) {
		case "missing":
			return errOrderNotFound
		case "panic":
			panic("boom")
		}
		c.Set("Location", "/orders/"+strconv.Itoa(int(n)))
		c.Set("Set-Cookie", "session=1")
		return Created(c, string(c.Body()))
	}
	c, err := config.New(config.WithOverrides(map[string]any{"idempotency": map[string]any{
		"enabled": true,
		"routes":  map[string]any{"required": []any{"POST /orders"}, "optional": []any{"POST /notes"}},
	}}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(config.ReplaceCfg(c))
	srv := New(func(r *fiber.App) {
		r.Post("/orders", create)
		r.Post("/notes", create)
		r.Post("/uploads", create)
	})
	if err := srv.Init(t.Context()); err != nil {
		t.Fatal(err)
	}
	post := func(t *testing.T, path, key, body string) (int, http.Header, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if key != "" {
			req.Header.Set(idempotency.Header, key)
		}
		resp, err := srv.App().Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, resp.Header, string(b)
	}

	tests := []struct {
		name, path, key, body string
		status                int
		runs                  int32 // of the request and its retry
	}{
		{"success", "/orders", "ok", "a", 201, 1},
		{"contract error", "/orders", "missing", "missing", 404, 1},
		{"panic", "/orders", "panic", "panic", 500, 2},
		{"required without key", "/orders", "", "a", 400, 0},
		{"optional", "/notes", "ok", "a", 201, 1},
		{"optional without key", "/notes", "", "a", 201, 2},
		{"path that Fiber also routes", "/Orders/", "", "a", 400, 0},
		{"route not listed", "/uploads", "ok", "a", 201, 2},
		{"other body", "/orders", "ok", "b", 400, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runs.Store(0)
			status, header, body := post(t, tt.path, tt.key, tt.body)
			status2, header2, body2 := post(t, tt.path, tt.key, tt.body)
			if status != tt.status || status2 != tt.status || body != body2 {
				t.Errorf("first = %d %s, retry = %d %s; want the same %d", status, body, status2, body2, tt.status)
			}
			if n := runs.Load(); n != tt.runs {
				t.Errorf("handler ran %d times, want %d", n, tt.runs)
			}
			if tt.runs != 1 {
				return
			}
			if header.Get(idempotency.ReplayedHeader) != "" || header2.Get(idempotency.ReplayedHeader) != "true" {
				t.Errorf("want %s on the retry only", idempotency.ReplayedHeader)
			}
			for _, name := range []string{"Location", "Content-Type"} {
				if header.Get(name) != header2.Get(name) {
					t.Errorf("%s = %q, want %q", name, header2.Get(name), header.Get(name))
				}
			}
			if header2.Get("Set-Cookie") != "" || header.Get(RequestIDHeader) == header2.Get(RequestIDHeader) {
				t.Errorf("want neither the cookie nor the request ID of the first response: %v", header2)
			}
		})
	}
}
