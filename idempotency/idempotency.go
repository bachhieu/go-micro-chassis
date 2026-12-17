// Package idempotency lets a client repeat a request without running it
// twice: the first request with an Idempotency-Key runs the handler, and the
// next ones get its response. The config turns it on in the servers of
// transport/http and transport/fiber, and lists the routes to check, with an
// optional TTL at the end:
//
//	idempotency:
//	  enabled: true
//	  redis_client: cache # a client of section redis; empty: in memory
//	  routes:
//	    required:
//	      - "POST /orders 72h"
//	      - "POST /orders/{id}/pay"
//	    optional:
//	      - "POST /notes"
//
// A route of the config that the service does not serve is not an error: the
// server logs the routes when it starts, check them after a change.
//
// A key belongs to one method and path, and clients choose it at random, such
// as a UUID. A repeated request gets:
//   - the stored status, headers and body, with the header
//     Idempotency-Replayed: true, once the first one has finished;
//   - ErrInProgress (409) while the first one still runs;
//   - ErrKeyReused (400) when its query, its body or one of
//     Config.CallerHeaders is not the same.
//
// Responses below 500 are stored, except 429 and 499 (the client is gone).
// After any other response, or a panic, the key is free again and a retry runs
// the handler: a handler that can fail halfway must undo what it did, for
// example with a transaction.
//
// This is not exactly-once: when the process dies, or the store fails, after
// the handler did its work and before its response is stored, a retry later
// than Config.LockTTL runs the handler again.
//
// The whole response is held in memory and stored: do not use it on a route
// that streams. Set-Cookie is not stored.
package idempotency

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/contract"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// Headers of the requests and the responses.
const (
	// Header carries the key, chosen by the client: a new one for each
	// operation, the same one for its retries.
	Header = "Idempotency-Key"
	// ReplayedHeader is "true" on a stored response.
	ReplayedHeader = "Idempotency-Replayed"
)

// maxKeyLen bounds a key sent by a client.
const maxKeyLen = 255

// storeTimeout bounds the write after the handler, which does not stop when
// the client goes away.
const storeTimeout = 5 * time.Second

// Errors answered to the client. A store that fails on a required route is
// contract.ErrUnavailable.
var (
	// ErrInvalidKey means the key is missing on a required route, or too long.
	ErrInvalidKey = contract.InvalidArgument(400990, "header Idempotency-Key is required")
	// ErrKeyReused means the key was used with another query or body, or by
	// another caller.
	ErrKeyReused = contract.InvalidArgument(400991, "Idempotency-Key was already used for another request")
	// ErrInProgress means the first request with the key still runs: retry
	// later with the same key.
	ErrInProgress = contract.Conflict(409990, "a request with this Idempotency-Key is in progress")
)

// Guard checks the keys of the requests. Create it with Load or New; it is
// safe for concurrent use.
type Guard struct {
	store  Store
	cfg    Config
	routes *routes
}

// Load returns the guard that the config section idempotency asks for, or nil
// when it is not enabled. server is the name of the server that uses it, for
// the log.
func Load(ctx context.Context, server string) (*Guard, error) {
	cfg := DefaultConfig()
	if err := config.UnmarshalKey(section, &cfg); err != nil {
		return nil, fmt.Errorf("idempotency: %w", err)
	}
	if !cfg.Enabled {
		return nil, nil //nolint:nilnil // a nil Guard means it is off
	}
	store, err := openStore(cfg)
	if err != nil {
		return nil, fmt.Errorf("idempotency: %w", err)
	}
	g, err := New(cfg, store)
	if err != nil {
		return nil, err
	}
	logger.Info(ctx, "idempotency enabled", "module", server,
		"store", cmp.Or(cfg.RedisClient, "memory"),
		"required", cfg.Routes.Required, "optional", cfg.Routes.Optional)
	return g, nil
}

// New returns a guard that keeps the keys in store.
func New(cfg Config, store Store) (*Guard, error) {
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("idempotency: %w", err)
	}
	routes, err := newRoutes(cfg)
	if err != nil {
		return nil, fmt.Errorf("idempotency: %w", err)
	}
	return &Guard{store: store, cfg: cfg, routes: routes}, nil
}

// Match returns the route of a request, and false when the config does not
// list it: the handler then runs without Begin. escapedPath is the path as the
// client sent it.
func (g *Guard) Match(method, escapedPath string) (Route, bool) {
	return g.routes.match(method, escapedPath)
}

// Request is what a transport passes to Begin.
type Request struct {
	Key    string
	Method string
	Path   string
	Query  string
	Body   []byte
	// Header returns a header of the request, for Config.CallerHeaders.
	Header func(name string) string
}

// Response is what the handler answered.
type Response struct {
	Status int         `json:"status"`
	Header http.Header `json:"header,omitempty"`
	Body   []byte      `json:"body,omitempty"`
}

// record is the value of a key. Response is nil while the handler runs.
type record struct {
	Owner       string    `json:"owner"`
	Fingerprint string    `json:"fingerprint"`
	Response    *Response `json:"response,omitempty"`
}

// Call is a checked request. When Replay is set, the transport answers it.
// Else it runs the handler, then calls Finish, or Cancel when there is no
// response.
type Call struct {
	Replay *Response

	guard    *Guard
	ttl      time.Duration // of the response
	key      string
	rec      record
	reserved []byte // the encoded rec in the store; nil once finished
}

// Begin checks the key of r, a request of route. It returns a nil Call when the handler must run
// without the check, which only an optional route allows, and else an error for the
// client, see the package documentation.
func (g *Guard) Begin(ctx context.Context, route Route, r Request) (*Call, error) {
	switch {
	case r.Key == "" && !route.required:
		return nil, nil //nolint:nilnil // a nil Call means no check
	case r.Key == "":
		return nil, ErrInvalidKey
	case len(r.Key) > maxKeyLen:
		return nil, ErrInvalidKey.WithMessage(fmt.Sprintf("header Idempotency-Key is longer than %d characters", maxKeyLen))
	}

	// The caller is part of the fingerprint, not of the key: a client that got
	// a new token in between is refused instead of running the handler twice.
	content := []string{r.Query, string(r.Body)}
	for _, name := range g.cfg.CallerHeaders {
		content = append(content, r.Header(name))
	}
	c := &Call{
		guard: g,
		ttl:   route.ttl,
		key:   g.cfg.KeyPrefix + digest(r.Method, r.Path, r.Key),
		rec:   record{Owner: rand.Text(), Fingerprint: digest(content...)},
	}
	reserved, err := json.Marshal(c.rec)
	if err != nil {
		return nil, fmt.Errorf("idempotency: encode reservation: %w", err)
	}
	existing, err := g.store.Reserve(ctx, c.key, reserved, g.cfg.LockTTL)
	var first record
	if err == nil && existing != nil {
		err = json.Unmarshal(existing, &first)
	}
	switch {
	case err != nil && !route.required:
		logger.Warn(ctx, "idempotency key not checked", "err", err)
		return nil, nil //nolint:nilnil // a nil Call means no check
	case err != nil:
		return nil, contract.ErrUnavailable.Wrap(fmt.Errorf("idempotency: reserve key: %w", err))
	case existing == nil:
		c.reserved = reserved
		return c, nil
	case first.Fingerprint != c.rec.Fingerprint:
		return nil, ErrKeyReused
	case first.Response == nil:
		return nil, ErrInProgress
	default:
		c.Replay = first.Response
		return c, nil
	}
}

// Finish stores resp for the next requests with the key, or frees the key when
// resp is a failure that a retry may fix. An error of the store is only
// logged: the handler has done its work, so the client must get resp.
func (c *Call) Finish(ctx context.Context, resp Response) {
	if c.reserved == nil {
		return
	}
	if resp.Status >= http.StatusInternalServerError || resp.Status == http.StatusTooManyRequests || resp.Status == contract.StatusClientGone {
		c.Cancel(ctx)
		return
	}
	reserved := c.reserved
	c.reserved = nil

	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), storeTimeout)
	defer cancel()
	c.rec.Response = &resp
	value, err := json.Marshal(c.rec)
	if err == nil {
		err = c.guard.store.Replace(ctx, c.key, reserved, value, c.ttl)
	}
	if err != nil {
		logger.Error(ctx, "idempotent response not stored, a retry may run again", "err", err)
	}
}

// Cancel frees the key, so that a retry runs the handler. It does nothing
// after Finish: defer it to free the key after a panic.
func (c *Call) Cancel(ctx context.Context) {
	if c.reserved == nil {
		return
	}
	reserved := c.reserved
	c.reserved = nil

	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), storeTimeout)
	defer cancel()
	if err := c.guard.store.Release(ctx, c.key, reserved); err != nil {
		logger.Warn(ctx, "idempotency key not released, retries wait for lock_ttl",
			"lock_ttl", c.guard.cfg.LockTTL, "err", err)
	}
}

// notStored are the headers that belong to one response only.
var notStored = []string{"Set-Cookie", "Content-Length", "Date", "Connection", "Transfer-Encoding"}

// HandlerHeader returns the headers to store: those of after that the handler
// set or changed. The ones in before, such as the request ID, belong to each
// request.
func HandlerHeader(before, after http.Header) http.Header {
	h := http.Header{}
	for name, values := range after {
		if !slices.Contains(notStored, name) && !slices.Equal(before[name], values) {
			h[name] = slices.Clone(values)
		}
	}
	return h
}

// digest hashes parts with their lengths, so that moving a byte from one part
// to the next gives another digest.
func digest(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		_, _ = fmt.Fprintf(h, "%d:%s", len(p), p) // a hash never fails
	}
	return hex.EncodeToString(h.Sum(nil))
}
