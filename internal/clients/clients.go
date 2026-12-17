// Package clients is the base of the modules that hold named clients of one
// kind, such as storage/s3 and auth/login: it creates the clients of a config
// section, keeps them, checks them and closes them. An adapter only writes an
// Opener.
package clients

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

// Errors of Manager.Client.
var (
	ErrNotFound = errors.New("client not found")
	ErrNotReady = errors.New("client not ready")
)

// Opener is what differs between the adapters.
type Opener[T any] interface {
	// Open creates the client called name from its config section.
	Open(ctx context.Context, name, section string) (T, error)
	// Check reports whether the client works.
	Check(ctx context.Context, client T) error
	// Close frees what Open created.
	Close(client T)
}

// Manager is the module that holds the clients.
type Manager[T any] struct {
	section, category string
	opener            Opener[T]

	mu      sync.RWMutex
	clients map[string]T // guarded by mu; nil before Init and after Stop
}

var _ app.Module = (*Manager[any])(nil)

// New returns the manager of the clients in section, one key per client.
func New[T any](section, category string, opener Opener[T]) *Manager[T] {
	return &Manager[T]{section: section, category: category, opener: opener}
}

// Name returns the config section.
func (m *Manager[T]) Name() string { return m.section }

// Category returns the category of the module.
func (m *Manager[T]) Category() string { return m.category }

// Validate does nothing: Init reads and validates the config.
func (*Manager[T]) Validate(context.Context) error { return nil }

// Init creates every client of the section. If one fails, it closes the others.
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
	names := sortedNames(section.Clients)
	clients := make(map[string]T, len(names))
	var errs []error
	for _, name := range names {
		client, err := m.opener.Open(ctx, name, m.section+"."+name)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: client %q: %w", m.section, name, err))
			continue
		}
		clients[name] = client
	}
	if err := errors.Join(errs...); err != nil {
		m.closeAll(clients)
		return err
	}

	m.mu.Lock()
	m.clients = clients
	m.mu.Unlock()
	logger.Info(ctx, "clients ready", "module", m.section, "clients", names)
	return nil
}

// Start returns at once: the clients are ready after Init.
func (*Manager[T]) Start(context.Context, func()) error { return nil }

// Check checks every client.
func (m *Manager[T]) Check(ctx context.Context) error {
	m.mu.RLock()
	clients := m.clients // never changed once set
	m.mu.RUnlock()
	if clients == nil {
		return fmt.Errorf("%s: %w", m.section, ErrNotReady)
	}
	var errs []error
	for _, name := range sortedNames(clients) {
		if err := m.opener.Check(ctx, clients[name]); err != nil {
			errs = append(errs, fmt.Errorf("%s: client %q: %w", m.section, name, err))
		}
	}
	return errors.Join(errs...)
}

// Stop closes every client; Client returns ErrNotReady from now on. Register the
// manager before what uses it, so that it stops after.
func (m *Manager[T]) Stop(context.Context) error {
	m.mu.Lock()
	clients := m.clients
	m.clients = nil
	m.mu.Unlock()
	m.closeAll(clients)
	return nil
}

// Client returns the client of that name, ErrNotReady or ErrNotFound.
func (m *Manager[T]) Client(name string) (T, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	client, ok := m.clients[name]
	switch {
	case m.clients == nil:
		return client, fmt.Errorf("%s: %w: %q", m.section, ErrNotReady, name)
	case !ok:
		return client, fmt.Errorf("%s: %w: %q", m.section, ErrNotFound, name)
	}
	return client, nil
}

func (m *Manager[T]) closeAll(clients map[string]T) {
	for _, name := range sortedNames(clients) {
		m.opener.Close(clients[name])
	}
}

func sortedNames[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }
