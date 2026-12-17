package httpserver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/contract"
)

var errOrderNotFound = contract.NotFound(404101, "order not found")

// TestResponses replaces the logger of the process: not parallel.
func TestResponses(t *testing.T) {
	var logs bytes.Buffer
	useLogger(t, slog.New(slog.NewTextHandler(&logs, nil)))

	tests := map[string]struct {
		handler HandlerFunc
		status  int
		body    string
		logged  string
	}{
		"ok": {
			handler: func(w http.ResponseWriter, _ *http.Request) error { return OK(w, 1) },
			status:  200, body: `{"code":0,"message":"success","data":1}`,
		},
		"created": {
			handler: func(w http.ResponseWriter, _ *http.Request) error { return Created(w, 1) },
			status:  201, body: `{"code":0,"message":"success","data":1}`,
		},
		"page": {
			handler: func(w http.ResponseWriter, r *http.Request) error {
				p, err := PageRequest(r)
				if err != nil {
					return err
				}
				return OKPage(w, []int{1}, p.Of(5))
			},
			status: 200, body: `{"code":0,"message":"success","data":[1],"paging":{"page":2,"page_size":20,"total":5}}`,
		},
		"cursor": {
			handler: func(w http.ResponseWriter, r *http.Request) error {
				c, err := CursorRequest(r)
				if err != nil {
					return err
				}
				return OKCursor(w, c.Limit, "next")
			},
			status: 400, body: `{"code":400000,"message":"limit must be a number from 1 to 100"}`,
		},
		"contract error": {
			handler: func(http.ResponseWriter, *http.Request) error { return fmt.Errorf("get: %w", errOrderNotFound) },
			status:  404, body: `{"code":404101,"message":"order not found"}`,
		},
		"other error": {
			handler: func(http.ResponseWriter, *http.Request) error { return errors.New("sql: secret") },
			status:  500, body: `{"code":500000,"message":"internal server error"}`, logged: "sql: secret",
		},
		"data that cannot be encoded": {
			handler: func(w http.ResponseWriter, _ *http.Request) error { return OK(w, make(chan int)) },
			status:  500, body: `{"code":500000,"message":"internal server error"}`, logged: "unsupported type",
		},
		"panic": {
			handler: func(http.ResponseWriter, *http.Request) error { panic("boom") },
			status:  500, body: `{"code":500000,"message":"internal server error"}`, logged: "boom",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			logs.Reset()
			rec := httptest.NewRecorder()
			New(tt.handler, WithConfig(Config{})).routes().ServeHTTP(rec,
				httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/?page=2&limit=101", nil))
			if rec.Code != tt.status || rec.Body.String() != tt.body {
				t.Errorf("got  %d %s\nwant %d %s", rec.Code, rec.Body, tt.status, tt.body)
			}
			if got := rec.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
				t.Errorf("Content-Type = %q", got)
			}
			if tt.logged == "" && logs.Len() > 0 || !strings.Contains(logs.String(), tt.logged) {
				t.Errorf("want %q in the log, got %q", tt.logged, logs.String())
			}
		})
	}
}

// TestCORS replaces the package config instance: not parallel.
func TestCORS(t *testing.T) {
	c, err := config.New(config.WithOverrides(map[string]any{
		"servers.http.cors.allow_origins": []string{"https://admin.example.com"},
		"servers.http.cors.allow_methods": []string{"GET"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(config.ReplaceCfg(c))

	called := 0
	s := New(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called++ }))
	if err := s.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	if want := []string{"GET"}; !slices.Equal(s.cfg.CORS.AllowMethods, want) {
		t.Errorf("allow_methods = %v, want %v instead of the defaults", s.cfg.CORS.AllowMethods, want)
	}

	req := httptest.NewRequestWithContext(context.Background(), http.MethodOptions, "/orders", nil)
	req.Header.Set("Origin", "https://admin.example.com")
	req.Header.Set("Access-Control-Request-Method", "GET")
	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent || rec.Header().Get("Access-Control-Allow-Methods") != "GET" || called != 0 {
		t.Errorf("preflight = %d %v, handler called %d times", rec.Code, rec.Header(), called)
	}

	req = httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/orders", nil)
	req.Header.Set("Origin", "https://admin.example.com")
	rec = httptest.NewRecorder()
	s.routes().ServeHTTP(rec, req)
	if rec.Header().Get("Access-Control-Allow-Origin") != "https://admin.example.com" || called != 1 {
		t.Errorf("request = %v, handler called %d times", rec.Header(), called)
	}

	cfg := DefaultConfig()
	cfg.CORS.AllowOrigins = []string{"admin.example.com"}
	if err := New(nil, WithConfig(cfg)).Init(context.Background()); err == nil {
		t.Error("Init accepted an origin without a scheme")
	}
}
