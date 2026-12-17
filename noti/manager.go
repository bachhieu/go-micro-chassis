package noti

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// OpenFunc creates the client called name from its config section. It does not
// send anything: a provider that is down must not stop the service.
type OpenFunc[T any] func(ctx context.Context, name, section string) (T, error)

// Manager is the module of one channel: it creates the named clients. A channel
// has a single one, behind its Module and GetClient.
type Manager[T any] struct {
	section string
	open    OpenFunc[T]

	mu      sync.RWMutex
	clients map[string]T // guarded by mu; nil before Init and after Stop
}

var _ app.Module = (*Manager[any])(nil)

// NewManager returns the manager of channel, whose section is noti.<channel>.
func NewManager[T any](channel string, open OpenFunc[T]) *Manager[T] {
	return &Manager[T]{section: "noti." + channel, open: open}
}

// Name returns the config section of the channel.
func (m *Manager[T]) Name() string { return m.section }

// Category returns "notification".
func (*Manager[T]) Category() string { return "notification" }

// Validate does nothing: Init reads and validates the config.
func (*Manager[T]) Validate(context.Context) error { return nil }

// Init creates every client of the section.
func (m *Manager[T]) Init(ctx context.Context) error {
	var section struct {
		Clients map[string]any `koanf:",remain"`
	}
	if err := config.UnmarshalKey(m.section, &section); err != nil {
		return fmt.Errorf("%s: %w", m.section, err)
	}
	if len(section.Clients) == 0 {
		return fmt.Errorf("%s: no clients configured", m.section)
	}
	names := slices.Sorted(maps.Keys(section.Clients))
	clients := make(map[string]T, len(names))
	var errs []error
	for _, name := range names {
		client, err := m.open(ctx, name, m.section+"."+name)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: client %q: %w", m.section, name, err))
			continue
		}
		clients[name] = client
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}

	m.mu.Lock()
	m.clients = clients
	m.mu.Unlock()
	logger.Info(ctx, "notification clients ready", "module", m.section, "clients", names)
	return nil
}

// Start returns at once: the clients are ready after Init.
func (*Manager[T]) Start(context.Context, func()) error { return nil }

// Check always succeeds: asking the provider on every probe would cost a
// request, and a provider that is down does not make the service unhealthy.
func (*Manager[T]) Check(context.Context) error { return nil }

// Stop makes Client return ErrClientNotReady. Register the channel before what
// uses it, so that it stops after.
func (m *Manager[T]) Stop(context.Context) error {
	m.mu.Lock()
	m.clients = nil
	m.mu.Unlock()
	return nil
}

// Client returns the client of that name, ErrClientNotReady or
// ErrClientNotFound.
func (m *Manager[T]) Client(name string) (T, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	client, ok := m.clients[name]
	switch {
	case m.clients == nil:
		return client, fmt.Errorf("%s: %w: %q", m.section, ErrClientNotReady, name)
	case !ok:
		return client, fmt.Errorf("%s: %w: %q", m.section, ErrClientNotFound, name)
	}
	return client, nil
}
