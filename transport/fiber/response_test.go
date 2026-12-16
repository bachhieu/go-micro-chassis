package fiberserver

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"

	"github.com/bachhieu/go-micro-chassis/contract"
)

var errOrderNotFound = contract.NotFound(404201, "order not found")

// TestResponses replaces the logger of the process: not parallel.
func TestResponses(t *testing.T) {
	logs := &lockedWriter{}
	useLogger(t, slog.New(slog.NewTextHandler(logs, nil)))

	routes := func(r *fiber.App) {
		r.Get("/ok", func(c fiber.Ctx) error { return OK(c, 1) })
		r.Get("/created", func(c fiber.Ctx) error { return Created(c, 1) })
		r.Get("/page", func(c fiber.Ctx) error {
			p, err := PageRequest(c)
			if err != nil {
				return err
			}
			return OKPage(c, []int{1}, p.Of(5))
		})
		r.Get("/cursor", func(c fiber.Ctx) error {
			q, err := CursorRequest(c)
			if err != nil {
				return err
			}
			return OKCursor(c, q.Limit, "next")
		})
		r.Get("/missing", func(fiber.Ctx) error { return fmt.Errorf("get: %w", errOrderNotFound) })
		r.Get("/sql", func(fiber.Ctx) error { return errors.New("sql: secret") })
		r.Get("/encode", func(c fiber.Ctx) error { return OK(c, make(chan int)) })
		r.Get("/teapot", func(fiber.Ctx) error { return fiber.NewError(fiber.StatusTeapot, "short") })
	}
	tests := []struct {
		path   string
		status int
		body   string
	}{
		{"/ok", 200, `{"code":0,"message":"success","data":1}`},
		{"/created", 201, `{"code":0,"message":"success","data":1}`},
		{"/page?page=2", 200, `{"code":0,"message":"success","data":[1],"paging":{"page":2,"page_size":20,"total":5}}`},
		{"/page?page=0", 400, `{"code":400000,"message":"page must be a number from 1 to 2147483647"}`},
		{"/cursor?limit=5", 200, `{"code":0,"message":"success","data":5,"paging":{"next_cursor":"next"}}`},
		{"/missing", 404, `{"code":404201,"message":"order not found"}`},
		{"/sql", 500, `{"code":500000,"message":"internal server error"}`},
		{"/encode", 500, `{"code":500000,"message":"internal server error"}`},
		{"/teapot", 418, `{"code":418000,"message":"short"}`},
		{"/unknown", 404, `{"code":404000,"message":"Not Found"}`},
	}
	for name, opts := range map[string][]Option{"access log": nil, "no access log": {WithoutAccessLog()}} {
		url := start(t, newTestServer(routes, opts...))
		for _, tt := range tests {
			if status, _, body := get(t, url+tt.path, nil); status != tt.status || body != tt.body {
				t.Errorf("%s, GET %s\ngot  %d %s\nwant %d %s", name, tt.path, status, body, tt.status, tt.body)
			}
		}
	}
	if n := strings.Count(logs.String(), "sql: secret"); n != 2 {
		t.Errorf("the cause is logged %d times, want once per request (2):\n%s", n, logs)
	}
}

func TestCORS(t *testing.T) {
	t.Parallel()

	const site = "https://admin.example.com"
	cfg := DefaultConfig()
	cfg.CORS.AllowOrigins = []string{site}
	url := start(t, newTestServer(func(r *fiber.App) {
		r.Get("/missing", func(fiber.Ctx) error { return errOrderNotFound })
	}, WithConfig(cfg)))

	req, err := http.NewRequestWithContext(t.Context(), http.MethodOptions, url+"/missing", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", site)
	req.Header.Set("Access-Control-Request-Method", "GET")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent || resp.Header.Get("Access-Control-Allow-Origin") != site || resp.Header.Get("Access-Control-Allow-Methods") == "" {
		t.Errorf("preflight = %d %v", resp.StatusCode, resp.Header)
	}

	// The browser must be able to read errors too.
	status, header, _ := get(t, url+"/missing", http.Header{"Origin": {site}})
	if status != http.StatusNotFound || header.Get("Access-Control-Allow-Origin") != site {
		t.Errorf("error = %d %v", status, header)
	}

	cfg.CORS.AllowOrigins = []string{"admin.example.com"}
	if err := New(nil, WithConfig(cfg)).Init(t.Context()); err == nil {
		t.Error("Init accepted an origin without a scheme")
	}
}
