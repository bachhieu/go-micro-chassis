// Package httpclient calls other services over HTTP. It is a module with named
// clients, one per service, from the section clients.http.<name>:
//
//	_ = a.Register(httpclient.Module())
//
//	// after the app has started:
//	payment, err := httpclient.GetClient("payment")
//	if err != nil {
//		return err
//	}
//	var p Payment
//	err = payment.Get(ctx, "/payments/"+url.PathEscape(id), &p)
//
// An answer that is not a success is an *Error. It tells what the other service
// said, which is not what the caller of this one must hear: turn the ones that
// mean something into an error of your own, and return the others as they are,
// which is an internal error for the caller.
//
//	if httpclient.StatusOf(err) == http.StatusNotFound {
//		return ErrPaymentNotFound.Wrap(err)
//	}
//
// Every request has a timeout, carries the X-Request-ID of ctx and the trace,
// makes a client span and is measured in http_client_request_duration_seconds,
// through the global providers. Retries and the circuit breaker are off until the
// config turns them on.
package httpclient

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/contract"
	"github.com/bachhieu/go-micro-chassis/internal/clients"
	"github.com/bachhieu/go-micro-chassis/resilience/circuitbreaker"
)

// RequestIDHeader is the header that carries the request ID, the one the servers
// of the chassis read.
const RequestIDHeader = "X-Request-ID"

// Errors of GetClient. Match them with errors.Is.
var (
	// ErrClientNotFound means no client of that name is configured.
	ErrClientNotFound = clients.ErrNotFound
	// ErrClientNotReady means the module has not finished Init, or has stopped.
	ErrClientNotReady = clients.ErrNotReady
)

// manager holds the clients of the process (ADR 0003).
var manager = clients.New[*Client](section, "client", opener{})

// Module returns the module to register, before what uses its clients. It does
// not connect: a service that is down fails its calls, not this one.
func Module() app.Module { return manager }

// GetClient returns the client of that name, ErrClientNotReady or
// ErrClientNotFound.
func GetClient(name string) (*Client, error) { return manager.Client(name) }

// Client calls one service. It is safe for concurrent use.
type Client struct {
	name      string
	cfg       ClientConfig
	base      string // without a slash at the end
	transport *http.Transport
	http      *http.Client
	breaker   *circuitbreaker.Breaker // nil when it is off
	log       contract.AccessLog
}

// New returns a client. name is for the logs and the errors.
func New(name string, cfg ClientConfig) (*Client, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConnsPerHost = cfg.MaxIdleConnsPerHost
	transport.MaxIdleConns = 0 // each client has one host
	c := &Client{
		name:      name,
		cfg:       cfg,
		base:      strings.TrimRight(cfg.BaseURL, "/"),
		transport: transport,
		http:      &http.Client{Transport: otelhttp.NewTransport(transport, otelhttp.WithSpanNameFormatter(spanName(name))), Timeout: cfg.Timeout},
		log:       contract.AccessLog{Enabled: cfg.AccessLog, SlowThreshold: cfg.SlowThreshold},
	}
	if cfg.Breaker.FailureThreshold > 0 {
		breaker, err := circuitbreaker.New(name, cfg.Breaker)
		if err != nil {
			return nil, fmt.Errorf("breaker: %w", err)
		}
		c.breaker = breaker
	}
	return c, nil
}

// Close closes the idle connections.
func (c *Client) Close() { c.transport.CloseIdleConnections() }

// URL returns the URL of path on the service.
func (c *Client) URL(path string) (string, error) {
	if !strings.HasPrefix(path, "/") {
		return "", fmt.Errorf("%s: the path must start with /", c.name)
	}
	return c.base + path, nil
}

// errServer tells the breaker about an answer that is a failure of the service.
var errServer = errors.New("server error")

// Do sends req once, for what Get, Post, ... cannot do, such as a file. Any answer
// is a success, as with http.Client. The caller closes its body, and reads it
// within the timeout of the client. Make the URL of req with URL.
func (c *Client) Do(req *http.Request) (*http.Response, error) {
	ctx := req.Context()
	if id := contract.RequestIDFrom(ctx); id != "" && req.Header.Get(RequestIDHeader) == "" {
		req = req.Clone(ctx)
		req.Header.Set(RequestIDHeader, id)
	}
	begin := time.Now()
	resp, err := c.send(req)

	attrs := []any{slog.String("client", c.name), slog.String("method", req.Method), slog.String("path", req.URL.Path)}
	if resp != nil {
		attrs = append(attrs, slog.Int("status", resp.StatusCode))
	} else {
		attrs = append(attrs, slog.Any("err", err))
	}
	c.log.Log(ctx, "http call", false, time.Since(begin), attrs...)
	return resp, err
}

// send sends req through the breaker.
func (c *Client) send(req *http.Request) (*http.Response, error) {
	if c.breaker == nil {
		return c.roundTrip(req)
	}
	var resp *http.Response
	err := c.breaker.Do(req.Context(), func(context.Context) error {
		var err error
		resp, err = c.roundTrip(req) //nolint:bodyclose // the caller of Do closes it
		if err == nil && resp.StatusCode >= http.StatusInternalServerError {
			return errServer
		}
		return err
	})
	if err != nil && !errors.Is(err, errServer) {
		return nil, err
	}
	return resp, nil
}

func (c *Client) roundTrip(req *http.Request) (*http.Response, error) {
	resp, err := c.http.Do(req)
	if err != nil {
		// Without the URL: its query may hold what must not be logged.
		if e, ok := errors.AsType[*url.Error](err); ok {
			err = e.Err
		}
		return nil, fmt.Errorf("%s: %s %s: %w", c.name, req.Method, req.URL.Path, err)
	}
	return resp, nil
}

// opener creates the clients of the module.
type opener struct{}

func (opener) Open(_ context.Context, name, section string) (*Client, error) {
	cfg := DefaultClientConfig()
	if err := config.UnmarshalKey(section, &cfg); err != nil {
		return nil, err
	}
	return New(name, cfg) //nolint:contextcheck // it does nothing that ctx could stop
}

// Check always succeeds: this service must stay ready when another one is down,
// or one failure would take them all down.
func (opener) Check(context.Context, *Client) error { return nil }

func (opener) Close(c *Client) { c.Close() }

// spanName names the client spans of the client name after the method and the
// service called ("POST catalog"): the URL may hold IDs, and the trace list
// shows where each call went.
func spanName(name string) func(string, *http.Request) string {
	return func(_ string, r *http.Request) string { return r.Method + " " + name }
}
