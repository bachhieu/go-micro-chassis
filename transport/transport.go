package transport

import (
	"context"
)

// Server is the Transport made of a Backend. It does what every type of server
// needs: the name, the address, the listener, and the order of Serve and
// Shutdown.
type Transport struct {
	t transport
}

type transport interface {
	Name() string
	Init(ctx context.Context) error
	Serve(ctx context.Context, ready func()) error
	Shutdown(ctx context.Context) error
}

func New(t transport) Transport { return Transport{t} }

// Init calls the Transport's Init(ctx) error method, if it has one, to read
// its config before any module starts.
func (m Transport) Init(ctx context.Context) error {
	return m.t.Init(ctx) //nolint:wrapcheck // lifecycle wraps it in *apperr.Error
}

func (m Transport) Name() string { return m.t.Name() }

func (m Transport) Category() string { return "Transport" }

func (m Transport) Validate(context.Context) error { return nil }

func (m Transport) Check(context.Context) error { return nil }

func (m Transport) Start(ctx context.Context, ready func()) error {
	return m.t.Serve(ctx, ready) //nolint:wrapcheck // lifecycle wraps it in *apperr.Error
}

func (m Transport) Stop(ctx context.Context) error {
	return m.t.Shutdown(ctx) //nolint:wrapcheck // lifecycle wraps it in *apperr.Error
}
