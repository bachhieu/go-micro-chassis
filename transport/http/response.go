package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/bachhieu/go-micro-chassis/contract"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// HandlerFunc is a handler that returns its error. The error is answered with
// Error:
//
//	mux.Handle("GET /orders/{id}", httpserver.HandlerFunc(getOrder))
type HandlerFunc func(w http.ResponseWriter, r *http.Request) error

// ServeHTTP calls f and answers its error.
func (f HandlerFunc) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if err := f(w, r); err != nil {
		Error(w, r, err)
	}
}

// OK answers 200 with data.
func OK(w http.ResponseWriter, data any) error {
	return write(w, http.StatusOK, contract.OK(data))
}

// Created answers 201 with data.
func Created(w http.ResponseWriter, data any) error {
	return write(w, http.StatusCreated, contract.OK(data))
}

// OKPage answers 200 with one page of a list.
func OKPage(w http.ResponseWriter, data any, page contract.Page) error {
	return write(w, http.StatusOK, contract.OKPage(data, page))
}

// OKCursor answers 200 with a part of a list; next is the cursor of the part
// after it, "" when there is none.
func OKCursor(w http.ResponseWriter, data any, next string) error {
	return write(w, http.StatusOK, contract.OKCursor(data, next))
}

// Error answers err with the status, code and message of its contract.Error.
// For any other error the client only sees contract.ErrInternal. Errors of
// the server (5xx) are logged with their cause. A request canceled because its
// client is gone gets contract.StatusClientGone.
func Error(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, context.Canceled) && errors.Is(r.Context().Err(), context.Canceled) {
		w.WriteHeader(contract.StatusClientGone)
		return
	}
	e := contract.From(err)
	if e.Kind() >= contract.KindInternal {
		logger.Error(r.Context(), "http request failed", "err", err)
	}
	_ = write(w, int(e.Kind()), contract.Fail(e)) // a code and a message always encode
}

// PageRequest reads the query parameters page and page_size.
func PageRequest(r *http.Request) (contract.PageRequest, error) {
	q := r.URL.Query()
	return contract.ParsePage(q.Get("page"), q.Get("page_size")) //nolint:wrapcheck // a contract.Error for the client
}

// CursorRequest reads the query parameters cursor and limit.
func CursorRequest(r *http.Request) (contract.CursorRequest, error) {
	q := r.URL.Query()
	return contract.ParseCursor(q.Get("cursor"), q.Get("limit")) //nolint:wrapcheck // a contract.Error for the client
}

// write encodes before it sends anything, so data that cannot be encoded is
// still answered as an error.
func write(w http.ResponseWriter, status int, body contract.Response) error {
	b, err := json.Marshal(body)
	if err != nil {
		return contract.ErrInternal.Wrap(err)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(b) // the client is gone: nobody is left to answer
	return nil
}
