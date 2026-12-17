// Package transport turns a server (transport/http, transport/fiber,
// transport/grpc, admin) into the app.Module that chassis.New runs.
package transport

import (
	"context"
)

// Transport runs a server as an app.Module. Create it with New.
type Transport struct {
	t transport
}

// transport is what every type of server implements. Serve calls ready once it
// listens and returns nil after Shutdown.
type transport interface {
	Name() string
	Addr() string
	Init(ctx context.Context) error
	Serve(ctx context.Context, ready func()) error
	Shutdown(ctx context.Context) error
}

// New returns t as a module.
func New(t transport) Transport { return Transport{t} }

// Init reads the config of the server before any module starts.
func (m Transport) Init(ctx context.Context) error {
	return m.t.Init(ctx) //nolint:wrapcheck // lifecycle wraps it in *apperr.Error
}

// Name returns the name of the server.
func (m Transport) Name() string { return m.t.Name() }

// Addr returns the address the server listens on; the banner shows it.
func (m Transport) Addr() string { return m.t.Addr() }

// Category returns "Transport".
func (m Transport) Category() string { return "Transport" }

// Validate does nothing: Init checks the config.
func (m Transport) Validate(context.Context) error { return nil }

// Check does nothing: a server that fails ends Start.
func (m Transport) Check(context.Context) error { return nil }

// Start serves until Stop.
func (m Transport) Start(ctx context.Context, ready func()) error {
	return m.t.Serve(ctx, ready) //nolint:wrapcheck // lifecycle wraps it in *apperr.Error
}

// Stop drains the server within the deadline of ctx.
func (m Transport) Stop(ctx context.Context) error {
	return m.t.Shutdown(ctx) //nolint:wrapcheck // lifecycle wraps it in *apperr.Error
}
