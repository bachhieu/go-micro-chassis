package fiberserver

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"

	"github.com/bachhieu/go-micro-chassis/contract"
)

// A code is declared once per process, so not inside the test.
var errOrderNotFound = contract.NotFound(404201, "order not found")

func TestResponses(t *testing.T) {
	logs := recordLogs(t)
	_, url := start(t, nil, func(r *fiber.App) {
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
		r.Get("/missing", func(fiber.Ctx) error {
			return fmt.Errorf("get: %w", errOrderNotFound)
		})
		r.Get("/sql", func(fiber.Ctx) error { return errors.New("sql: secret") })
		r.Get("/encode", func(c fiber.Ctx) error { return OK(c, make(chan int)) })
		r.Get("/down", func(fiber.Ctx) error { return fiber.NewError(fiber.StatusServiceUnavailable, "down") })
		r.Get("/teapot", func(fiber.Ctx) error { return fiber.NewError(fiber.StatusTeapot, "short") })
	})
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
		{"/down", 503, `{"code":503000,"message":"down"}`},
		{"/teapot", 418, `{"code":418000,"message":"short"}`},
		{"/unknown", 404, `{"code":404000,"message":"Not Found"}`},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			if status, _, body := get(t, url+tt.path, nil); status != tt.status || body != tt.body {
				t.Errorf("got  %d %s\nwant %d %s", status, body, tt.status, tt.body)
			}
		})
	}
	if n := strings.Count(logs.String(), "sql: secret"); n != 1 {
		t.Errorf("the cause is logged %d times, want once:\n%s", n, logs)
	}
	if got := logs.String(); !strings.Contains(got, "err=down") || strings.Contains(got, "err=short") {
		t.Errorf("want the fiber.Error logged only with a 5xx status:\n%s", got)
	}
}
