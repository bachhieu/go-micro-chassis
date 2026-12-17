package httpserver

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/idempotency"
)

// TestIdempotency replaces the process config: not parallel.
func TestIdempotency(t *testing.T) {
	c, err := config.New(config.WithOverrides(map[string]any{"idempotency": map[string]any{
		"enabled": true,
		"routes":  map[string]any{"required": []any{"POST /orders"}, "optional": []any{"POST /notes"}},
	}}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(config.ReplaceCfg(c))
	runs := 0
	create := HandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
		runs++
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return err
		}
		if string(body) == "panic" && runs == 1 {
			panic("boom")
		}
		w.Header().Set("Location", "/orders/"+strconv.Itoa(runs))
		w.Header().Set("Set-Cookie", "session=1")
		return Created(w, string(body))
	})
	mux := http.NewServeMux()
	mux.Handle("POST /orders", create)
	mux.Handle("POST /notes", create)
	mux.Handle("POST /uploads", create)
	srv := New(mux)
	if err := srv.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	h := srv.srv.Handler

	post := func(path, key, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequestWithContext(context.Background(), http.MethodPost, path, strings.NewReader(body))
		if key != "" {
			r.Header.Set(idempotency.Header, key)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}

	if rec := post("/orders", "p", "panic"); rec.Code != 500 {
		t.Errorf("panic = %d, want 500", rec.Code)
	}
	if rec := post("/orders", "p", "panic"); rec.Code != 201 {
		t.Errorf("retry after a panic = %d, want 201", rec.Code)
	}

	runs = 0
	first, retry := post("/orders", "k", "a"), post("/orders", "k", "a")
	if runs != 1 {
		t.Errorf("handler ran %d times, want once", runs)
	}
	if first.Code != 201 || retry.Code != 201 || !bytes.Equal(first.Body.Bytes(), retry.Body.Bytes()) {
		t.Errorf("first = %d %s, retry = %d %s; want the same 201", first.Code, first.Body, retry.Code, retry.Body)
	}
	if first.Header().Get(idempotency.ReplayedHeader) != "" || retry.Header().Get(idempotency.ReplayedHeader) != "true" {
		t.Errorf("want %s on the retry only", idempotency.ReplayedHeader)
	}
	for _, name := range []string{"Location", "Content-Type"} {
		if got, want := retry.Header().Get(name), first.Header().Get(name); got != want || want == "" {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if first.Header().Get("Set-Cookie") == "" || retry.Header().Get("Set-Cookie") != "" {
		t.Error("want Set-Cookie on the first response only")
	}
	if a, b := first.Header().Get(RequestIDHeader), retry.Header().Get(RequestIDHeader); a == b {
		t.Errorf("request ID = %q twice, want one per request", a)
	}

	for name, tt := range map[string]struct {
		path, key, body string
		status          int
	}{
		"other body":           {"/orders", "k", "b", 400},
		"required without key": {"/orders", "", "a", 400},
		"optional without key": {"/notes", "", "a", 201},
		"route not listed":     {"/uploads", "big", strings.Repeat("a", maxIdempotentBody+1), 201},
		"body too large":       {"/orders", "big", strings.Repeat("a", maxIdempotentBody+1), 400},
	} {
		if rec := post(tt.path, tt.key, tt.body); rec.Code != tt.status {
			t.Errorf("%s = %d %s, want %d", name, rec.Code, rec.Body, tt.status)
		}
	}
}
