package contract_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/bachhieu/go-micro-chassis/contract"
)

var (
	errOrderNotFound = contract.NotFound(404001, "order not found")
	errSQL           = errors.New("sql: connection refused")
)

func TestResponseJSON(t *testing.T) {
	t.Parallel()

	page, err := contract.ParsePage("2", "10")
	if err != nil {
		t.Fatal(err)
	}
	tests := map[string]struct {
		res  contract.Response
		want string
	}{
		"data":        {contract.OK([]int{1}), `{"code":0,"message":"success","data":[1]}`},
		"no data":     {contract.OK(nil), `{"code":0,"message":"success"}`},
		"page":        {contract.OKPage([]int{1}, page.Of(11)), `{"code":0,"message":"success","data":[1],"paging":{"page":2,"page_size":10,"total":11}}`},
		"cursor":      {contract.OKCursor([]int{1}, "abc"), `{"code":0,"message":"success","data":[1],"paging":{"next_cursor":"abc"}}`},
		"last cursor": {contract.OKCursor([]int{1}, ""), `{"code":0,"message":"success","data":[1],"paging":{"next_cursor":""}}`},
		"error":       {contract.Fail(errOrderNotFound.Wrap(errSQL)), `{"code":404001,"message":"order not found"}`},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := json.Marshal(tt.res)
			if err != nil || string(got) != tt.want {
				t.Errorf("got  %s (%v)\nwant %s", got, err, tt.want)
			}
		})
	}
}

func TestDerivedErrors(t *testing.T) {
	t.Parallel()

	err := fmt.Errorf("get order: %w", errOrderNotFound.WithMessage("order 41 not found").Wrap(errSQL))
	if !errors.Is(err, errOrderNotFound) || !errors.Is(err, errSQL) || errors.Is(err, contract.ErrNotFound) {
		t.Errorf("errors.Is is wrong for %v", err)
	}
	if !strings.Contains(err.Error(), errSQL.Error()) {
		t.Errorf("%q misses the cause", err)
	}
	if errOrderNotFound.Message != "order not found" || errors.Unwrap(errOrderNotFound) != nil {
		t.Error("the declared error changed")
	}
}

func TestFrom(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		err  error
		want *contract.Error
		kind contract.Kind
	}{
		"contract error": {fmt.Errorf("get: %w", errOrderNotFound), errOrderNotFound, contract.KindNotFound},
		"deadline":       {fmt.Errorf("query: %w", context.DeadlineExceeded), contract.ErrTimeout, contract.KindTimeout},
		"other":          {errSQL, contract.ErrInternal, contract.KindInternal},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := contract.From(tt.err)
			if got.Code != tt.want.Code || got.Message != tt.want.Message || got.Kind() != tt.kind {
				t.Errorf("From = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestDeclarePanics(t *testing.T) {
	t.Parallel()

	for name, code := range map[string]int{"other kind": 500001, "too short": 404, "declared twice": errOrderNotFound.Code} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			defer func() {
				if recover() == nil {
					t.Errorf("NotFound(%d) did not panic", code)
				}
			}()
			_ = contract.NotFound(code, "x")
		})
	}
}

func TestDeclareEveryKind(t *testing.T) {
	t.Parallel()

	for kind, err := range map[contract.Kind]*contract.Error{
		400: contract.ErrInvalidArgument, 401: contract.ErrUnauthorized, 403: contract.ErrForbidden,
		404: contract.ErrNotFound, 409: contract.ErrConflict, 429: contract.ErrTooManyRequests,
		500: contract.ErrInternal, 503: contract.ErrUnavailable, 504: contract.ErrTimeout,
	} {
		if err.Kind() != kind {
			t.Errorf("%v has kind %d, want %d", err, err.Kind(), kind)
		}
	}
}

func TestParsePage(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		page, size string
		want       contract.PageRequest
		offset     int64
		wantErr    bool
	}{
		"defaults":     {want: contract.PageRequest{Page: 1, PageSize: contract.DefaultPageSize}},
		"third page":   {page: "3", size: "10", want: contract.PageRequest{Page: 3, PageSize: 10}, offset: 20},
		"largest size": {size: "100", want: contract.PageRequest{Page: 1, PageSize: 100}},
		"too large":    {size: "101", wantErr: true},
		"zero page":    {page: "0", wantErr: true},
		"huge page":    {page: "9999999999", wantErr: true},
		"not a number": {page: "x", wantErr: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := contract.ParsePage(tt.page, tt.size)
			if tt.wantErr {
				if !errors.Is(err, contract.ErrInvalidArgument) {
					t.Fatalf("error = %v, want ErrInvalidArgument", err)
				}
				return
			}
			if err != nil || got != tt.want || got.Offset() != tt.offset {
				t.Errorf("got %+v offset %d (%v), want %+v offset %d", got, got.Offset(), err, tt.want, tt.offset)
			}
		})
	}
}

func TestParseCursor(t *testing.T) {
	t.Parallel()

	got, err := contract.ParseCursor("abc", "")
	if want := (contract.CursorRequest{Cursor: "abc", Limit: contract.DefaultPageSize}); err != nil || got != want {
		t.Errorf("got %+v (%v), want %+v", got, err, want)
	}
	if _, err := contract.ParseCursor("", "101"); !errors.Is(err, contract.ErrInvalidArgument) {
		t.Errorf("limit 101: %v, want ErrInvalidArgument", err)
	}
}
