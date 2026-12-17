package idempotency_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/contract"
	"github.com/bachhieu/go-micro-chassis/idempotency"
)

var errDown = errors.New("store down")

type memoryStore struct {
	mu     sync.Mutex
	values map[string][]byte // guarded by mu
	ttl    time.Duration     // guarded by mu: of the last write
	err    error             // guarded by mu: returned by every method
}

func (s *memoryStore) fail(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err = err
}

func (s *memoryStore) Reserve(_ context.Context, key string, value []byte, ttl time.Duration) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	if v, ok := s.values[key]; ok {
		return v, nil
	}
	if s.values == nil {
		s.values = map[string][]byte{}
	}
	s.values[key], s.ttl = value, ttl
	return nil, nil
}

func (s *memoryStore) Replace(ctx context.Context, key string, old, value []byte, ttl time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := errors.Join(s.err, ctx.Err()); err != nil {
		return err
	}
	if !bytes.Equal(s.values[key], old) {
		return idempotency.ErrReservationLost
	}
	s.values[key], s.ttl = value, ttl
	return nil
}

func (s *memoryStore) Release(ctx context.Context, key string, old []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := errors.Join(s.err, ctx.Err()); err != nil {
		return err
	}
	if bytes.Equal(s.values[key], old) {
		delete(s.values, key)
	}
	return nil
}

func newGuard(t *testing.T, store idempotency.Store) *idempotency.Guard {
	t.Helper()
	cfg := idempotency.DefaultConfig()
	cfg.Enabled = true
	cfg.Routes = idempotency.Routes{
		Required: []string{"/orders", "/notes", "POST /payments/{id}/Refund 72h"},
		Optional: []string{"POST /optional", "/orders/{id}"},
	}
	g, err := idempotency.New(cfg, store)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func request() idempotency.Request {
	return idempotency.Request{
		Key: "k", Method: "POST", Path: "/orders", Query: "a=1", Body: []byte("body"),
		Header: http.Header{"Authorization": {"alice"}}.Get,
	}
}

// check matches r and begins it.
func check(t *testing.T, ctx context.Context, g *idempotency.Guard, r idempotency.Request) (*idempotency.Call, error) { //nolint:revive // t first, as in every helper
	t.Helper()
	route, ok := g.Match(r.Method, r.Path)
	if !ok {
		t.Fatalf("no route for %s %s", r.Method, r.Path)
	}
	return g.Begin(ctx, route, r)
}

// begin fails the test unless the handler has to run.
func begin(t *testing.T, g *idempotency.Guard, r idempotency.Request) *idempotency.Call {
	t.Helper()
	call, err := check(t, context.Background(), g, r)
	if err != nil || call == nil || call.Replay != nil {
		t.Fatalf("Begin = %+v, %v; want a call to run", call, err)
	}
	return call
}

func TestRetryGetsTheStoredResponse(t *testing.T) {
	t.Parallel()
	for _, status := range []int{200, 201, 400, 404, 409} {
		store := &memoryStore{}
		g := newGuard(t, store)
		call := begin(t, g, request())
		if store.ttl != time.Minute {
			t.Errorf("reservation ttl = %v, want lock_ttl", store.ttl)
		}
		if _, err := check(t, context.Background(), g, request()); !errors.Is(err, idempotency.ErrInProgress) {
			t.Errorf("while it runs: %v, want ErrInProgress", err)
		}

		want := idempotency.Response{Status: status, Header: http.Header{"Location": {"/orders/1"}}, Body: []byte("\xff created")}
		ctx, cancel := context.WithCancel(context.Background())
		cancel() // the client went away
		call.Finish(ctx, want)
		call.Cancel(ctx) // the deferred one
		if store.ttl != 24*time.Hour {
			t.Errorf("response ttl = %v, want ttl", store.ttl)
		}

		retry, err := check(t, context.Background(), g, request())
		if err != nil || retry == nil || retry.Replay == nil || !reflect.DeepEqual(*retry.Replay, want) {
			t.Errorf("retry = %+v, %v; want %+v", retry, err, want)
		}
	}
}

func TestFailureFreesTheKey(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(*idempotency.Call){
		"500":    func(c *idempotency.Call) { c.Finish(context.Background(), idempotency.Response{Status: 500}) },
		"429":    func(c *idempotency.Call) { c.Finish(context.Background(), idempotency.Response{Status: 429}) },
		"499":    func(c *idempotency.Call) { c.Finish(context.Background(), idempotency.Response{Status: 499}) },
		"cancel": func(c *idempotency.Call) { c.Cancel(context.Background()) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g := newGuard(t, &memoryStore{})
			end(begin(t, g, request()))
			begin(t, g, request())
		})
	}
}

func TestKeyBelongsToOneOperation(t *testing.T) {
	t.Parallel()
	g := newGuard(t, &memoryStore{})
	begin(t, g, request())

	for name, change := range map[string]func(*idempotency.Request){
		"other body":  func(r *idempotency.Request) { r.Body = []byte("other") },
		"other query": func(r *idempotency.Request) { r.Query = "a=2" },
		"other caller": func(r *idempotency.Request) {
			r.Header = http.Header{"Authorization": {"bob"}}.Get
		},
		"other cookie": func(r *idempotency.Request) {
			r.Header = http.Header{"Authorization": {"alice"}, "Cookie": {"session=bob"}}.Get
		},
	} {
		r := request()
		change(&r)
		if _, err := check(t, context.Background(), g, r); !errors.Is(err, idempotency.ErrKeyReused) {
			t.Errorf("%s: %v, want ErrKeyReused", name, err)
		}
	}
	for _, change := range []func(*idempotency.Request){
		func(r *idempotency.Request) { r.Key = "k2" },
		func(r *idempotency.Request) { r.Method = "PATCH" },
		func(r *idempotency.Request) { r.Path = "/notes" },
	} {
		r := request()
		change(&r)
		begin(t, g, r)
	}
}

func TestRequiredAndOptionalRoutes(t *testing.T) {
	t.Parallel()
	long := string(make([]byte, 256))
	tests := []struct {
		name, path, key string
		down            error
		want            error // nil: runs without the check
	}{
		{"required without key", "/orders", "", nil, idempotency.ErrInvalidKey},
		{"required with store down", "/orders", "k", errDown, contract.ErrUnavailable},
		{"required with long key", "/orders", long, nil, idempotency.ErrInvalidKey},
		{"optional without key", "/optional", "", nil, nil},
		{"optional with store down", "/optional", "k", errDown, nil},
		{"optional with long key", "/optional", long, nil, idempotency.ErrInvalidKey},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			g := newGuard(t, &memoryStore{err: tt.down})
			call, err := check(t, context.Background(), g, idempotency.Request{Key: tt.key, Method: "POST", Path: tt.path, Header: http.Header{}.Get})
			if call != nil || !errors.Is(err, tt.want) {
				t.Errorf("Begin = %+v, %v; want nil, %v", call, err, tt.want)
			}
		})
	}
}

func TestMatch(t *testing.T) {
	t.Parallel()
	g := newGuard(t, &memoryStore{})
	for _, tt := range []struct {
		method, path string
		want         bool
	}{
		{"POST", "/orders", true},
		{"PATCH", "/orders", true}, // a route without a method
		{"POST", "/ORDERS/", true},
		{"POST", "/orders/1", true},
		{"POST", "/orders/1/items", false},
		{"POST", "/payments/1/refund", true},
		{"POST", "/payments/a%2Fb/refund", true},
		{"GET", "/payments/1/refund", false},
		{"POST", "/%zz", false},
		{"POST", "/", false},
		{"POST", "", false},
	} {
		if _, got := g.Match(tt.method, tt.path); got != tt.want {
			t.Errorf("Match(%s %q) = %v, want %v", tt.method, tt.path, got, tt.want)
		}
	}
}

func TestRouteTTLWins(t *testing.T) {
	t.Parallel()
	store := &memoryStore{}
	r := request()
	r.Path = "/payments/1/refund"
	begin(t, newGuard(t, store), r).Finish(context.Background(), idempotency.Response{Status: 201})
	if store.ttl != 72*time.Hour {
		t.Errorf("ttl = %v, want 72h", store.ttl)
	}
}

func TestStoreFailureAfterTheHandlerKeepsTheReservation(t *testing.T) {
	t.Parallel()
	store := &memoryStore{}
	g := newGuard(t, store)
	call := begin(t, g, request())
	store.fail(errDown)
	call.Finish(context.Background(), idempotency.Response{Status: 201})
	store.fail(nil)
	call.Cancel(context.Background())
	if _, err := check(t, context.Background(), g, request()); !errors.Is(err, idempotency.ErrInProgress) {
		t.Errorf("retry = %v, want ErrInProgress: the work was done", err)
	}
}

func TestConcurrentRequestsRunOnce(t *testing.T) {
	t.Parallel()
	g := newGuard(t, &memoryStore{})
	var runs atomic.Int32
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if call, err := check(t, context.Background(), g, request()); err == nil && call.Replay == nil {
				runs.Add(1)
				call.Finish(context.Background(), idempotency.Response{Status: 201})
			}
		})
	}
	wg.Wait()
	if n := runs.Load(); n != 1 {
		t.Errorf("handler ran %d times, want once", n)
	}
}

// routes returns an enabled section with the required and then the optional
// routes.
func routes(lists ...[]any) map[string]any {
	r := map[string]any{"required": lists[0]}
	if len(lists) > 1 {
		r["optional"] = lists[1]
	}
	return map[string]any{"enabled": true, "routes": r}
}

// with returns routes("/a") with key set to value.
func with(key string, value any) map[string]any {
	section := routes([]any{"/a"})
	section[key] = value
	return section
}

// TestLoad replaces the process config: not parallel.
func TestLoad(t *testing.T) {
	redis := &memoryStore{}
	open := func(client string) (idempotency.Store, error) {
		if client != "cache" {
			return nil, errDown
		}
		return redis, nil
	}
	tests := []struct {
		name    string
		section map[string]any
		off, ok bool
	}{
		{name: "no section", off: true, ok: true},
		{name: "off", section: with("enabled", false), off: true, ok: true},
		{name: "memory", section: routes([]any{"/a"}), ok: true},
		{name: "redis", section: with("redis_client", "cache"), ok: true},
		{name: "unknown redis client", section: with("redis_client", "other")},
		{name: "no memory", section: with("memory_max_bytes", 0)},
		{name: "ttl", section: with("ttl", "1h"), ok: true},
		{name: "ttl under lock_ttl", section: with("ttl", "1s")},
		{name: "no lock_ttl", section: with("lock_ttl", "0s")},
		{name: "no prefix", section: with("key_prefix", "")},
		{name: "no routes", section: map[string]any{"enabled": true}},
		{name: "routes", section: routes([]any{"POST /a 72h", "/b", "PUT /c/{id}"}, []any{"POST /c/{id}"}), ok: true},
		{name: "bad ttl", section: routes([]any{"POST /a 72"})},
		{name: "short ttl", section: routes([]any{"POST /a 1s"})},
		{name: "no path", section: routes([]any{"POST"})},
		{name: "empty route", section: routes([]any{""})},
		{name: "no slash", section: routes([]any{"POST api/1"})},
		{name: "unknown method", section: routes([]any{"PSOT /a"})},
		{name: "too many words", section: routes([]any{"POST /a /b"})},
		{name: "bad wildcard", section: routes([]any{"POST /a/{id"})},
		{name: "in both lists", section: routes([]any{"POST /a"}, []any{"POST /A 48h"})},
		{name: "ambiguous", section: routes([]any{"/a/{x}/c", "/a/b/{y}"})},
	}

	useSection(t, with("redis_client", "cache"))
	if _, err := idempotency.Load(context.Background(), "http"); err == nil {
		t.Error("redis_client without redb: Load = nil, want an error")
	}
	idempotency.RegisterRedis(open)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useSection(t, tt.section)
			g, err := idempotency.Load(context.Background(), "http")
			if (err == nil) != tt.ok || (g == nil) != (tt.off || !tt.ok) {
				t.Errorf("Load = %v, %v; want ok = %v, off = %v", g, err, tt.ok, tt.off)
			}
		})
	}
}

func TestMemoryStore(t *testing.T) {
	useSection(t, routes([]any{"/orders"}))
	g, err := idempotency.Load(context.Background(), "http")
	if err != nil {
		t.Fatal(err)
	}
	begin(t, g, request()).Cancel(context.Background())
	begin(t, g, request()).Finish(context.Background(), idempotency.Response{Status: 201})
	if call, err := check(t, context.Background(), g, request()); err != nil || call.Replay == nil || call.Replay.Status != 201 {
		t.Errorf("retry = %+v, %v; want the stored 201", call, err)
	}
}

func useSection(t *testing.T, section map[string]any) {
	t.Helper()
	values := map[string]any{}
	if section != nil {
		values["idempotency"] = section
	}
	c, err := config.New(config.WithOverrides(values))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(config.ReplaceCfg(c))
}
