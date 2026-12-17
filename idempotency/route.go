package idempotency

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Route is how the requests of a configured route are checked. Get it from
// Guard.Match.
type Route struct {
	required bool
	ttl      time.Duration
}

// routes finds the Route of a request with the matching rules of
// http.ServeMux, whatever the transport.
type routes struct {
	mux       *http.ServeMux
	byPattern map[string]Route
}

var methods = []string{
	http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete,
}

func newRoutes(cfg Config) (*routes, error) {
	rs := &routes{mux: http.NewServeMux(), byPattern: map[string]Route{}}
	var errs []error
	for _, s := range cfg.Routes.Required {
		errs = append(errs, rs.add(s, true, cfg))
	}
	for _, s := range cfg.Routes.Optional {
		errs = append(errs, rs.add(s, false, cfg))
	}
	return rs, errors.Join(errs...)
}

// add reads a route such as "POST /orders 72h".
func (rs *routes) add(s string, required bool, cfg Config) (err error) {
	defer func() {
		if rec := recover(); rec != nil { // how ServeMux refuses a pattern
			err = fmt.Errorf("%v", rec)
		}
		if err != nil {
			err = fmt.Errorf("route %q: %w", s, err)
		}
	}()

	fields := strings.Fields(s)
	ttl := cfg.TTL
	if n := len(fields); n > 1 && !strings.Contains(fields[n-1], "/") {
		if ttl, err = time.ParseDuration(fields[n-1]); err != nil {
			return fmt.Errorf("ttl: %w", err)
		}
		if ttl < cfg.LockTTL {
			return errors.New("ttl must be >= lock_ttl")
		}
		fields = fields[:n-1]
	}
	if n := len(fields); n == 0 || n > 2 || !strings.HasPrefix(fields[n-1], "/") {
		return errors.New(`must look like "POST /orders" or "POST /orders 72h"`)
	}
	if len(fields) == 2 && !slices.Contains(methods, fields[0]) {
		return fmt.Errorf("unknown method %q", fields[0])
	}

	// Fiber ignores the case of a path by default.
	fields[len(fields)-1] = strings.ToLower(fields[len(fields)-1])
	pattern := strings.Join(fields, " ")
	if _, ok := rs.byPattern[pattern]; ok {
		return errors.New("listed twice")
	}
	rs.mux.Handle(pattern, http.NotFoundHandler())
	rs.byPattern[pattern] = Route{required: required, ttl: ttl}
	return nil
}

// match ignores the case and a slash at the end of the path, as Fiber does by
// default: a looser match than the router checks a request that gets a 404,
// a stricter one would leave a route unprotected.
func (rs *routes) match(method, escapedPath string) (Route, bool) {
	path := strings.ToLower(escapedPath)
	if route, ok := rs.lookup(method, path); ok {
		return route, true
	}
	if trimmed := strings.TrimSuffix(path, "/"); trimmed != path {
		return rs.lookup(method, trimmed)
	}
	return Route{}, false
}

func (rs *routes) lookup(method, escapedPath string) (Route, bool) {
	path, err := url.PathUnescape(escapedPath)
	if err != nil {
		path = escapedPath
	}
	_, pattern := rs.mux.Handler(&http.Request{Method: method, URL: &url.URL{Path: path, RawPath: escapedPath}})
	route, ok := rs.byPattern[pattern]
	return route, ok
}
