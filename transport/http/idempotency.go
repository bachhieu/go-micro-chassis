package httpserver

import (
	"bytes"
	"errors"
	"io"
	"maps"
	"net/http"

	"github.com/bachhieu/go-micro-chassis/contract"
	"github.com/bachhieu/go-micro-chassis/idempotency"
)

// maxIdempotentBody bounds the request body that idempotent reads: 4 MiB, the
// default limit of transport/fiber.
const maxIdempotentBody = 4 << 20

// idempotent runs next once per Idempotency-Key and answers the retries with
// the stored response, on the routes listed in the config; see package
// idempotency. On these routes, a request body over 4 MiB is refused.
func idempotent(next http.Handler, guard *idempotency.Guard) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		route, ok := guard.Match(r.Method, r.URL.EscapedPath())
		if !ok {
			next.ServeHTTP(w, r)
			return
		}
		ctx := r.Context()
		req := idempotency.Request{
			Key:    r.Header.Get(idempotency.Header),
			Method: r.Method,
			Path:   r.URL.Path,
			Query:  r.URL.RawQuery,
			Header: r.Header.Get,
		}
		if req.Key != "" {
			var err error
			if req.Body, err = readBody(w, r); err != nil {
				Error(w, r, err)
				return
			}
		}
		call, err := guard.Begin(ctx, route, req)
		if err != nil {
			Error(w, r, err)
			return
		}
		if call == nil {
			next.ServeHTTP(w, r)
			return
		}
		if call.Replay != nil {
			maps.Copy(w.Header(), call.Replay.Header)
			w.Header().Set(idempotency.ReplayedHeader, "true")
			send(w, call.Replay.Status, call.Replay.Body)
			return
		}

		defer call.Cancel(ctx)
		before := w.Header().Clone()
		buf := &bufferedWriter{header: w.Header()}
		next.ServeHTTP(buf, r)
		if buf.status == 0 {
			buf.status = http.StatusOK
		}
		call.Finish(ctx, idempotency.Response{
			Status: buf.status,
			Header: idempotency.HandlerHeader(before, w.Header()),
			Body:   buf.body.Bytes(),
		})
		send(w, buf.status, buf.body.Bytes())
	})
}

// readBody reads the body of r and puts it back for the handler.
func readBody(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxIdempotentBody))
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		return nil, contract.ErrInvalidArgument.WithMessage("request body is too large")
	case err != nil:
		return nil, contract.ErrInvalidArgument.Wrap(err)
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	return body, nil
}

func send(w http.ResponseWriter, status int, body []byte) {
	w.WriteHeader(status)
	if len(body) > 0 {
		_, _ = w.Write(body) //nolint:gosec // what the handler wrote, with its Content-Type
	}
}

// bufferedWriter holds a response back until it is stored.
type bufferedWriter struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (w *bufferedWriter) Header() http.Header { return w.header }

func (w *bufferedWriter) WriteHeader(code int) {
	if w.status == 0 && code >= http.StatusOK { // 1xx is not the response
		w.status = code
	}
}

func (w *bufferedWriter) Write(b []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	return w.body.Write(b) //nolint:wrapcheck // never fails
}
