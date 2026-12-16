package contract

import (
	"fmt"
	"math"
	"strconv"
)

// Number of items of a page or of a part after a cursor.
const (
	DefaultPageSize = 20
	MaxPageSize     = 100
)

// PageRequest asks for one page of a list. Use it where callers jump to any
// page and need the total. An endpoint takes a PageRequest or a
// CursorRequest, never both.
type PageRequest struct {
	Page     int // from 1
	PageSize int
}

// Page is the paging of the response to a PageRequest.
type Page struct {
	Page     int   `json:"page"`
	PageSize int   `json:"page_size"`
	Total    int64 `json:"total"`
}

// CursorRequest asks for the part of a list after Cursor. Use it for long
// lists that callers read in order.
type CursorRequest struct {
	Cursor string // "" for the first part
	Limit  int
}

// Cursor is the paging of the response to a CursorRequest.
type Cursor struct {
	// NextCursor is "" when there is nothing left.
	NextCursor string `json:"next_cursor"`
}

// ParsePage reads the parameters page and page_size. An empty one has its
// default, and a wrong one is an ErrInvalidArgument.
func ParsePage(page, pageSize string) (PageRequest, error) {
	p, err := parseInt("page", page, 1, math.MaxInt32)
	if err != nil {
		return PageRequest{}, err
	}
	size, err := parseInt("page_size", pageSize, DefaultPageSize, MaxPageSize)
	if err != nil {
		return PageRequest{}, err
	}
	return PageRequest{Page: p, PageSize: size}, nil
}

// ParseCursor reads the parameters cursor and limit. An empty limit has its
// default, and a wrong one is an ErrInvalidArgument.
func ParseCursor(cursor, limit string) (CursorRequest, error) {
	n, err := parseInt("limit", limit, DefaultPageSize, MaxPageSize)
	if err != nil {
		return CursorRequest{}, err
	}
	return CursorRequest{Cursor: cursor, Limit: n}, nil
}

// Offset returns how many items come before the page.
func (r PageRequest) Offset() int64 { return int64(r.Page-1) * int64(r.PageSize) }

// Of returns the paging of the response, for a list of total items.
func (r PageRequest) Of(total int64) Page {
	return Page{Page: r.Page, PageSize: r.PageSize, Total: total}
}

func parseInt(name, value string, fallback, highest int) (int, error) {
	if value == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(value)
	if err != nil || n < 1 || n > highest {
		return 0, ErrInvalidArgument.WithMessage(fmt.Sprintf("%s must be a number from 1 to %d", name, highest))
	}
	return n, nil
}
