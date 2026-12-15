// Package redb manages named Redis clients as an app module, as
// described in ADR 0003: InstallClientManager installs the package's
// default manager and returns it as a module to register; once the app has
// started, code anywhere gets a client by name with GetClient.
//
//	rc, err := redb.InstallClientManager() // reads section "redis"
//	if err != nil {
//		return err
//	}
//	_ = a.RegisterOptional(rc) // a cache: the app runs degraded without it
//
//	// after the app has started:
//	cache, err := redb.GetClient("cache")
//	if err != nil {
//		return fmt.Errorf("get redis client: %w", err)
//	}
//	val, err := cache.Get(ctx, key).Result()
//
// A client is a go-redis redis.UniversalClient: a single node, cluster or
// Sentinel client depending on its config. Init creates and pings every
// client and fails if one is unreachable; Stop closes them. The manager is
// an app.HealthChecker that pings every client.
//
// Every client is instrumented with OpenTelemetry
// (github.com/redis/go-redis/extra/redisotel): a client span per command or
// pipeline, as a child of the span in the context, so pass the request
// context to keep the trace going from the transport to Redis. Spans name
// the command (get, set, ...) but never record its arguments, which hold
// keys and values; AUTH and PING, sent by health checks, are not traced.
// Each client reports its pool stats as the db.client.connections.* metrics,
// labeled with the client name (pool.name), until Stop. Spans and metrics go
// to the global providers, which drop them until an SDK is installed (see
// package observability), or to those of WithTracerProvider and
// WithMeterProvider.
package redb

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/redis/go-redis/extra/redisotel/v9"
	"github.com/redis/go-redis/v9"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// Errors returned (wrapped) by GetClient, Manager.Client and
// InstallClientManager. Match them with errors.Is.
var (
	// ErrClientNotFound means no client of that name is configured.
	ErrClientNotFound = errors.New("redb: client not found")
	// ErrClientNotReady means the manager has not finished Init, or has
	// stopped: a module that uses the client is registered before the
	// manager, or runs after shutdown.
	ErrClientNotReady = errors.New("redb: client not ready")
	// ErrManagerNotInstalled means GetClient was called before
	// InstallClientManager.
	ErrManagerNotInstalled = errors.New("redb: client manager not installed")
	// ErrManagerAlreadyInstalled means InstallClientManager was called twice.
	ErrManagerAlreadyInstalled = errors.New("redb: client manager already installed")
)

// Manager creates, checks and closes named clients. It implements
// app.Module and app.HealthChecker. Create it with NewManager or
// InstallClientManager.
type Manager struct {
	section string
	cfg     Config
	cfgSet  bool
	log     logger.Logger
	// dialer replaces the network dialer; tests use an in-memory server.
	dialer func(ctx context.Context, network, addr string) (net.Conn, error)
	// tracing and metrics hold the WithTracerProvider and WithMeterProvider
	// options.
	tracing []redisotel.TracingOption
	metrics []redisotel.MetricsOption

	mu      sync.RWMutex
	clients map[string]redis.UniversalClient // guarded by mu; nil before Init and after Stop
	// done is closed by Stop to unregister the pool metrics of clients.
	done  chan struct{} // guarded by mu
	ready bool          // guarded by mu
}

var (
	_ app.Module        = (*Manager)(nil)
	_ app.HealthChecker = (*Manager)(nil)
)

// Option configures a Manager.
type Option func(*Manager)

// WithSection sets the config section, also the module name. The default
// is DefaultSection.
func WithSection(section string) Option {
	return func(m *Manager) {
		if section != "" {
			m.section = section
		}
	}
}

// WithConfig sets the config and skips the config section. Start each
// client from DefaultClientConfig.
func WithConfig(c Config) Option {
	return func(m *Manager) { m.cfg, m.cfgSet = c, true }
}

// WithLogger sets the logger. The default is logger.Default().
func WithLogger(l logger.Logger) Option {
	return func(m *Manager) {
		if l != nil {
			m.log = l
		}
	}
}

// WithTracerProvider sets where the client spans go. The default is the
// global provider (otel.GetTracerProvider).
func WithTracerProvider(tp trace.TracerProvider) Option {
	return func(m *Manager) { m.tracing = append(m.tracing, redisotel.WithTracerProvider(tp)) }
}

// WithMeterProvider sets where the db.client.connections.* metrics go. The
// default is the global provider (otel.GetMeterProvider).
func WithMeterProvider(mp metric.MeterProvider) Option {
	return func(m *Manager) { m.metrics = append(m.metrics, redisotel.WithMeterProvider(mp)) }
}

// NewManager returns a manager that is not the package default: use it
// where GetClient is not needed, or in tests that run in parallel.
func NewManager(opts ...Option) *Manager {
	m := &Manager{section: DefaultSection, log: logger.Default()}
	for _, opt := range opts {
		opt(m)
	}
	return m
}

// Name returns the config section of the manager.
func (m *Manager) Name() string { return m.section }

// Init reads the config section, unless WithConfig was given, then creates
// and pings every client. If one fails, it closes those already created.
func (m *Manager) Init(ctx context.Context) error {
	cfg := m.cfg
	if !m.cfgSet {
		var err error
		if cfg, err = load(m.section); err != nil && !errors.Is(err, config.ErrNotInitialized) {
			return fmt.Errorf("redb %s: %w", m.section, err)
		}
	}
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("redb %s: %w", m.section, err)
	}

	names := sortedNames(cfg.Clients)
	clients := make(map[string]redis.UniversalClient, len(names))
	done := make(chan struct{})
	for _, name := range names {
		c, err := m.open(ctx, name, cfg.Clients[name], done)
		if err != nil {
			close(done)
			return errors.Join(fmt.Errorf("redb %s: client %q: %w", m.section, name, err), closeAll(clients))
		}
		clients[name] = c
	}

	m.mu.Lock()
	m.clients, m.done, m.ready = clients, done, true
	m.mu.Unlock()
	m.log.Info(ctx, "redis clients ready", "module", m.section, "clients", names)
	return nil
}

// open creates and pings the client of that name; done unregisters its
// pool metrics.
func (m *Manager) open(ctx context.Context, name string, c ClientConfig, done chan struct{}) (redis.UniversalClient, error) {
	opts := c.options()
	opts.Dialer = m.dialer
	client := redis.NewUniversalClient(opts)
	if err := m.instrument(client, name, done); err != nil {
		return nil, errors.Join(err, client.Close())
	}

	ctx, cancel := context.WithTimeout(ctx, c.ConnectTimeout)
	defer cancel()
	if err := client.Ping(ctx).Err(); err != nil {
		return nil, errors.Join(fmt.Errorf("ping: %w", err), client.Close())
	}
	return client, nil
}

// instrument adds the tracing and metrics hooks to c. Arguments are left out
// of the spans: they hold keys and values.
func (m *Manager) instrument(c redis.UniversalClient, name string, done chan struct{}) error {
	tracing := append(slices.Clone(m.tracing),
		redisotel.WithDBStatement(false),
		redisotel.WithCommandFilter(untraced),
	)
	if err := redisotel.InstrumentTracing(c, tracing...); err != nil {
		return fmt.Errorf("instrument tracing: %w", err)
	}
	metrics := append(slices.Clone(m.metrics),
		redisotel.WithPoolName(name),
		redisotel.WithSemConvCompliantMetrics(true),
		redisotel.WithCloseChan(done),
	)
	if err := redisotel.InstrumentMetrics(c, metrics...); err != nil {
		return fmt.Errorf("instrument metrics: %w", err)
	}
	return nil
}

// untraced reports the commands left out of tracing: those of
// redisotel.DefaultCommandFilter (AUTH, which holds the password) and PING,
// sent by every health check.
func untraced(cmd redis.Cmder) bool {
	return redisotel.DefaultCommandFilter(cmd) || strings.EqualFold(cmd.Name(), "ping")
}

// Start returns at once: the clients are ready after Init.
func (m *Manager) Start(context.Context, func()) error { return nil }

// Stop closes every client and unregisters its pool metrics; GetClient
// returns ErrClientNotReady from now on.
// Register the manager before the transports so it stops after them.
func (m *Manager) Stop(context.Context) error {
	m.mu.Lock()
	clients, done := m.clients, m.done
	m.clients, m.done, m.ready = nil, nil, false
	m.mu.Unlock()
	if done != nil {
		close(done)
	}
	if err := closeAll(clients); err != nil {
		return fmt.Errorf("redb %s: %w", m.section, err)
	}
	return nil
}

// Check pings every client and reports those that fail.
func (m *Manager) Check(ctx context.Context) error {
	m.mu.RLock()
	clients, ready := maps.Clone(m.clients), m.ready
	m.mu.RUnlock()
	if !ready {
		return ErrClientNotReady
	}
	var errs []error
	for _, name := range sortedNames(clients) {
		if err := clients[name].Ping(ctx).Err(); err != nil {
			errs = append(errs, fmt.Errorf("client %q: %w", name, err))
		}
	}
	return errors.Join(errs...)
}

// Client returns the client of that name. It fails with ErrClientNotReady
// before Init has succeeded and after Stop, and with ErrClientNotFound for a
// name that is not configured.
func (m *Manager) Client(name string) (redis.UniversalClient, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if !m.ready {
		return nil, fmt.Errorf("%w: %q", ErrClientNotReady, name)
	}
	c, ok := m.clients[name]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrClientNotFound, name)
	}
	return c, nil
}

func closeAll(clients map[string]redis.UniversalClient) error {
	var errs []error
	for _, name := range sortedNames(clients) {
		if err := clients[name].Close(); err != nil {
			errs = append(errs, fmt.Errorf("client %q: close: %w", name, err))
		}
	}
	return errors.Join(errs...)
}

func sortedNames[V any](m map[string]V) []string {
	return slices.Sorted(maps.Keys(m))
}

// defaultManager is the manager behind GetClient; the only package-level
// state, allowed by ADR 0003.
var defaultManager atomic.Pointer[Manager]

// InstallClientManager creates the package default manager, used by
// GetClient, and returns it to register in the app. A second call returns
// ErrManagerAlreadyInstalled.
func InstallClientManager(opts ...Option) (*Manager, error) {
	m := NewManager(opts...)
	if !defaultManager.CompareAndSwap(nil, m) {
		return nil, ErrManagerAlreadyInstalled
	}
	return m, nil
}

// GetClient returns the client of that name from the default manager. See
// Manager.Client; it also fails with ErrManagerNotInstalled.
func GetClient(name string) (redis.UniversalClient, error) {
	m := defaultManager.Load()
	if m == nil {
		return nil, ErrManagerNotInstalled
	}
	return m.Client(name)
}

// ReplaceDefault makes m the default manager (nil uninstalls it) and returns
// a function that restores the previous one, for tests:
//
//	t.Cleanup(redb.ReplaceDefault(redb.NewManager(redb.WithConfig(cfg))))
//
// Tests that replace the default manager must not run in parallel.
func ReplaceDefault(m *Manager) (restore func()) {
	prev := defaultManager.Swap(m)
	return func() { defaultManager.Store(prev) }
}
