// Package httpapi calls the JSON API of a notification provider without
// leaking the token, which some providers take in the URL.
package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/bachhieu/go-micro-chassis/noti"
)

// maxResponse bounds what is read of a response.
const maxResponse = 1 << 20

// NewClient returns an HTTP client that gives up after timeout.
func NewClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, Transport: noRedirect{}}
}

// noRedirect removes the target of redirects, so that net/http returns the
// response as it is. Following one would carry the token to another place, and
// the error of a target that is not valid quotes it, maybe with the token.
type noRedirect struct{}

func (noRedirect) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := http.DefaultTransport.RoundTrip(req)
	if resp != nil {
		resp.Header.Del("Location")
	}
	return resp, err //nolint:wrapcheck // http.Client wraps it
}

// Post sends body as JSON and returns the status and the body of the response.
// Its errors do not hold the URL. The body of a success may be cut: the provider
// took the message, and an error would cause a second one.
func Post(ctx context.Context, client *http.Client, target string, header http.Header, body any) (int, []byte, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: encode message: %w", noti.ErrRejected, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(b))
	if err != nil {
		return 0, nil, withoutURL(err)
	}
	for name, values := range header {
		req.Header[name] = values
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, withoutURL(err)
	}
	defer resp.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse))
	if err != nil && !Success(resp.StatusCode) {
		return resp.StatusCode, nil, fmt.Errorf("read response: %w", err)
	}
	return resp.StatusCode, answer, nil
}

// Success reports whether status is 2xx.
func Success(status int) bool { return status >= 200 && status < 300 }

func withoutURL(err error) error {
	var e *url.Error
	if errors.As(err, &e) {
		return e.Err
	}
	return err
}

// StatusError is the error of a response that is not a success: ErrRejected,
// unless the provider asks to wait (429) or fails itself.
func StatusError(status int, reason string) error {
	if status >= 300 && status < 500 && status != http.StatusTooManyRequests && status != http.StatusRequestTimeout {
		return fmt.Errorf("%w: %d %s", noti.ErrRejected, status, reason)
	}
	return fmt.Errorf("%d %s", status, reason)
}
