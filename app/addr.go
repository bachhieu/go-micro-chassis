package app

import (
	"fmt"
	"net"

	"github.com/bachhieu/go-micro-chassis/app/apperr"
)

// Listener is implemented by modules that listen on a network address, such
// as servers. After Init, App compares the addresses of all modules and
// fails startup when two of them would bind the same port, before any
// module starts.
type Listener interface {
	// ListenAddr returns the configured address, such as ":8080" or
	// "127.0.0.1:9090", once Init has read the config. "" or port 0 means
	// no fixed address and is not checked.
	ListenAddr() string
}

// boundAddr is a host:port a module will bind.
type boundAddr struct {
	module, host, port string
}

// wildcard reports whether host binds every interface.
func wildcard(host string) bool { return host == "" || host == "0.0.0.0" || host == "::" }

// overlaps reports whether binding a and b would clash: same port, and the
// same host or a wildcard on either side.
func (a boundAddr) overlaps(b boundAddr) bool {
	return a.port == b.port && (a.host == b.host || wildcard(a.host) || wildcard(b.host))
}

// checkAddrs returns an error for the first module whose address clashes
// with an earlier one.
func checkAddrs(runs []*moduleRun) (*moduleRun, *apperr.Error) {
	var seen []boundAddr
	for _, r := range runs {
		if r.skipped || !r.initialized {
			continue
		}
		l, ok := r.m.(Listener)
		if !ok {
			continue
		}
		addr := l.ListenAddr()
		host, port, err := net.SplitHostPort(addr)
		if err != nil || port == "" || port == "0" {
			continue // unix socket, or no fixed port
		}
		if host == "localhost" {
			host = "127.0.0.1"
		}
		b := boundAddr{module: r.name, host: host, port: port}
		for _, prev := range seen {
			if b.overlaps(prev) {
				return r, &apperr.Error{
					Module: r.name,
					Phase:  apperr.PhaseInit,
					Code:   apperr.CodeAddrConflict,
					Cause:  fmt.Errorf("%w: %s is already used by module %q", apperr.ErrAddrConflict, addr, prev.module),
				}
			}
		}
		seen = append(seen, b)
	}
	return nil, nil
}
