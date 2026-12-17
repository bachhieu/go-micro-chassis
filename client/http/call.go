package httpclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/bachhieu/go-micro-chassis/contract"
	"github.com/bachhieu/go-micro-chassis/resilience/circuitbreaker"
	"github.com/bachhieu/go-micro-chassis/resilience/retry"
)

// idempotencyKey is the header that makes any request safe to repeat.
const idempotencyKey = "Idempotency-Key"

// ErrResponseTooLarge means the answer is longer than max_response_bytes.
var ErrResponseTooLarge = errors.New("httpclient: response is too large")

// Error is an answer that is not a success.
type Error struct {
	// Client is the name of the client.
	Client string
	// Method and Path are those of the request; the query is left out.
	Method, Path string
	// Status is the HTTP status.
	Status int
	// Code and Message are those of the contract.Response, 0 and "" when the body
	// is something else.
	Code    int
	Message string
	// Body is the body as it came. It is not in the text of the error.
	Body []byte
}

// Error implements error.
func (e *Error) Error() string {
	s := fmt.Sprintf("%s: %s %s: status %d", e.Client, e.Method, e.Path, e.Status)
	if e.Code != 0 {
		s += fmt.Sprintf(": %d %s", e.Code, e.Message)
	}
	return s
}

// StatusOf returns the HTTP status of the *Error in err, and 0 when there is none:
// the service did not answer.
func StatusOf(err error) int {
	if e, ok := errors.AsType[*Error](err); ok {
		return e.Status
	}
	return 0
}

// CallOption changes one call.
type CallOption func(*http.Request)

// WithHeader sets a header of the request.
func WithHeader(name, value string) CallOption {
	return func(r *http.Request) { r.Header.Set(name, value) }
}

// Get asks for path, such as "/orders?page=2", and decodes the answer into out, a
// pointer, or nil to ignore it. Escape what comes from outside, with
// url.PathEscape and url.Values.
//
// To get the paging of a contract.Response too, let out be a *contract.Response
// whose Data and Paging are pointers.
func (c *Client) Get(ctx context.Context, path string, out any, opts ...CallOption) error {
	return c.call(ctx, http.MethodGet, path, nil, out, opts)
}

// Post sends in as JSON to path and decodes the answer into out; see Get. in may
// be nil.
func (c *Client) Post(ctx context.Context, path string, in, out any, opts ...CallOption) error {
	return c.call(ctx, http.MethodPost, path, in, out, opts)
}

// Put sends in as JSON to path and decodes the answer into out; see Get.
func (c *Client) Put(ctx context.Context, path string, in, out any, opts ...CallOption) error {
	return c.call(ctx, http.MethodPut, path, in, out, opts)
}

// Patch sends in as JSON to path and decodes the answer into out; see Get.
func (c *Client) Patch(ctx context.Context, path string, in, out any, opts ...CallOption) error {
	return c.call(ctx, http.MethodPatch, path, in, out, opts)
}

// Delete deletes path and decodes the answer into out; see Get.
func (c *Client) Delete(ctx context.Context, path string, out any, opts ...CallOption) error {
	return c.call(ctx, http.MethodDelete, path, nil, out, opts)
}

func (c *Client) call(ctx context.Context, method, path string, in, out any, opts []CallOption) error {
	target, err := c.URL(path)
	if err != nil {
		return err
	}
	var body []byte
	if in != nil {
		if body, err = json.Marshal(in); err != nil {
			return fmt.Errorf("%s: encode request: %w", c.name, err)
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, target, http.NoBody)
	if err != nil {
		return fmt.Errorf("%s: the path %q is not valid", c.name, strings.SplitN(path, "?", 2)[0])
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, opt := range opts {
		opt(req)
	}

	if c.cfg.Retry.MaxAttempts == 1 || !repeatable(req) {
		return c.try(ctx, req, body, out)
	}
	return retry.Do(ctx, c.cfg.Retry, func(ctx context.Context) error {
		err := c.try(ctx, req, body, out)
		if err != nil && !worthRetry(err) {
			return retry.Permanent(err)
		}
		return err
	})
}

// repeatable reports whether req may be sent twice.
func repeatable(req *http.Request) bool {
	switch req.Method {
	case http.MethodGet, http.MethodPut, http.MethodDelete:
		return true
	}
	return req.Header.Get(idempotencyKey) != ""
}

// worthRetry reports whether another try may succeed.
func worthRetry(err error) bool {
	if errors.Is(err, circuitbreaker.ErrOpen) || errors.Is(err, errAnswer) {
		return false
	}
	switch StatusOf(err) {
	case 0, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

// errAnswer marks a success that cannot be read: it would be the same again.
var errAnswer = errors.New("cannot use the answer")

// try sends req once, with body, and reads the answer.
func (c *Client) try(ctx context.Context, req *http.Request, body []byte, out any) error {
	req = req.Clone(ctx)
	if body != nil {
		req.Body = io.NopCloser(bytes.NewReader(body))
		req.ContentLength = int64(len(body))
		// For net/http, which sends a request again on a new connection when the
		// server closed the one it took from the pool.
		req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil }
	}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	answer, err := io.ReadAll(io.LimitReader(resp.Body, c.cfg.MaxResponseBytes+1))
	switch {
	case err != nil:
		return fmt.Errorf("%s: %s %s: read the answer: %w", c.name, req.Method, req.URL.Path, err)
	case int64(len(answer)) > c.cfg.MaxResponseBytes:
		return fmt.Errorf("%s: %s %s: %w: %w", c.name, req.Method, req.URL.Path, errAnswer, ErrResponseTooLarge)
	}

	failure := &Error{Client: c.name, Method: req.Method, Path: req.URL.Path, Status: resp.StatusCode, Body: answer}
	success := resp.StatusCode >= 200 && resp.StatusCode < 300
	if c.cfg.Format == FormatJSON {
		if !success {
			return failure
		}
		return c.decode(req, answer, out)
	}

	var envelope struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if len(answer) > 0 {
		err = json.Unmarshal(answer, &envelope)
	}
	if !success || err == nil && envelope.Code != contract.CodeOK {
		if err == nil {
			failure.Code, failure.Message = envelope.Code, envelope.Message
		}
		return failure
	}
	if err != nil {
		return fmt.Errorf("%s: %s %s: %w: not a contract.Response: %w", c.name, req.Method, req.URL.Path, errAnswer, err)
	}
	if _, whole := out.(*contract.Response); whole {
		return c.decode(req, answer, out)
	}
	return c.decode(req, envelope.Data, out)
}

// decode decodes body into out. An answer without a body, or without data, leaves
// out as it is.
func (c *Client) decode(req *http.Request, body []byte, out any) error {
	if out == nil || len(body) == 0 {
		return nil
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("%s: %s %s: %w: %w", c.name, req.Method, req.URL.Path, errAnswer, err)
	}
	return nil
}
