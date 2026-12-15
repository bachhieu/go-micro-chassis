// Package sqldb manages named SQL database clients (PostgreSQL, MySQL)
// as an app module, as
// described in ADR 0003: InstallClientManager installs the package's
// default manager and returns it as a module to register; once the app has
// started, code anywhere gets a client by name with GetClient.
//
//	db, err := sqldb.InstallClientManager() // reads section "sql"
//	if err != nil {
//		return err
//	}
//	_ = a.Register(db, httpServer) // infrastructure first, transport last
//
//	// in a repository, after the app has started:
//	db, err := sqldb.GetClient("master")
//	if err != nil {
//		return fmt.Errorf("get sql client: %w", err)
//	}
//	row := db.QueryRowContext(ctx, "SELECT ...")
//
// A client is a *sql.DB, so database/sql tools (sqlc, sqlx, ...) work with
// it. Each client names its driver: postgres (pgx) or mysql
// (go-sql-driver/mysql); one service can mix both. Init opens and pings
// every client and fails if one is unreachable; Stop closes them. The
// manager is an app.HealthChecker that pings every client.
//
// Init never runs migrations. Manager.Migrator applies them as a separate
// step of the deploy (a migrate subcommand, a Kubernetes Job), and
// WithMinSchemaVersion makes Init fail when the schema is older than the
// code needs; see migrate.go for the file format.
package sqldb

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"sync/atomic"

	_ "github.com/go-sql-driver/mysql" // registers the "mysql" database/sql driver
	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" database/sql driver

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// Errors returned (wrapped) by GetClient, Manager.Client and
// InstallClientManager. Match them with errors.Is.
var (
	// ErrClientNotFound means no client of that name is configured.
	ErrClientNotFound = errors.New("sqldb: client not found")
	// ErrClientNotReady means the manager has not finished Init, or has
	// stopped: a module that uses the client is registered before the
	// manager, or runs after shutdown.
	ErrClientNotReady = errors.New("sqldb: client not ready")
	// ErrManagerNotInstalled means GetClient was called before
	// InstallClientManager.
	ErrManagerNotInstalled = errors.New("sqldb: client manager not installed")
	// ErrManagerAlreadyInstalled means InstallClientManager was called twice.
	ErrManagerAlreadyInstalled = errors.New("sqldb: client manager already installed")
)

// Manager opens, checks and closes named clients. It implements app.Module
// and app.HealthChecker. Create it with NewManager or InstallClientManager.
type Manager struct {
	section string
	cfg     Config
	cfgSet  bool
	log     logger.Logger
	driver  string // replaces every client's database/sql driver; tests use a fake one
	// minVersions is the minimum schema version per client name.
	minVersions map[string]int64
	// table replaces MigrationsTable; tests use their own.
	table string

	mu      sync.RWMutex
	clients map[string]*sql.DB // guarded by mu; nil before Init and after Stop
	drivers map[string]string  // guarded by mu: ClientConfig.Driver per client
	ready   bool               // guarded by mu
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

// WithMinSchemaVersion makes Init fail with ErrSchemaTooOld unless the
// client of that name has applied the migration version or a later one:
// set it to the latest migration the code needs, so a service deployed
// before its migration ran stops at startup instead of failing queries.
// A migrate subcommand builds its manager without it.
func WithMinSchemaVersion(name string, version int64) Option {
	return func(m *Manager) {
		if m.minVersions == nil {
			m.minVersions = map[string]int64{}
		}
		m.minVersions[name] = version
	}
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

// Init reads the config section, unless WithConfig was given, then opens
// and pings every client and checks the WithMinSchemaVersion versions. If
// one fails, it closes the clients already opened.
func (m *Manager) Init(ctx context.Context) error {
	cfg := m.cfg
	if !m.cfgSet {
		var err error
		if cfg, err = load(m.section); err != nil && !errors.Is(err, config.ErrNotInitialized) {
			return fmt.Errorf("sqldb %s: %w", m.section, err)
		}
	}
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("sqldb %s: %w", m.section, err)
	}

	names := sortedNames(cfg.Clients)
	clients := make(map[string]*sql.DB, len(names))
	for _, name := range names {
		db, err := m.open(ctx, cfg.Clients[name])
		if err != nil {
			return errors.Join(fmt.Errorf("sqldb %s: client %q: %w", m.section, name, err), closeAll(clients))
		}
		clients[name] = db
	}
	if err := m.checkSchemaVersions(ctx, cfg, clients); err != nil {
		return errors.Join(fmt.Errorf("sqldb %s: %w", m.section, err), closeAll(clients))
	}

	drivers := make(map[string]string, len(names))
	for _, name := range names {
		drivers[name] = cfg.Clients[name].Driver
	}
	m.mu.Lock()
	m.clients, m.drivers, m.ready = clients, drivers, true
	m.mu.Unlock()
	m.log.Info(ctx, "sql clients ready", "module", m.section, "clients", names)
	return nil
}

func (m *Manager) checkSchemaVersions(ctx context.Context, cfg Config, clients map[string]*sql.DB) error {
	for _, name := range sortedNames(m.minVersions) {
		db, ok := clients[name]
		if !ok {
			return fmt.Errorf("min schema version: %w: %q", ErrClientNotFound, name)
		}
		g := &Migrator{db: db, dialect: dialects[cfg.Clients[name].Driver], table: m.migrationsTable()}
		version, err := g.Version(ctx)
		if err != nil {
			return fmt.Errorf("client %q: %w", name, err)
		}
		if want := m.minVersions[name]; version < want {
			return fmt.Errorf("client %q: %w: %d, need %d or later: run the migrations", name, ErrSchemaTooOld, version, want)
		}
	}
	return nil
}

func (m *Manager) clientDriver(name string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.drivers[name]
}

func (m *Manager) migrationsTable() string {
	if m.table != "" {
		return m.table
	}
	return MigrationsTable
}

func (m *Manager) open(ctx context.Context, c ClientConfig) (*sql.DB, error) {
	driver := sqlDrivers[c.Driver]
	if m.driver != "" {
		driver = m.driver
	}
	db, err := sql.Open(driver, c.DSN.Reveal())
	if err != nil {
		return nil, fmt.Errorf("open: %w", err)
	}
	db.SetMaxOpenConns(c.MaxOpenConns)
	db.SetMaxIdleConns(c.MaxIdleConns)
	db.SetConnMaxLifetime(c.ConnMaxLifetime)
	db.SetConnMaxIdleTime(c.ConnMaxIdleTime)

	ctx, cancel := context.WithTimeout(ctx, c.ConnectTimeout)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		return nil, errors.Join(fmt.Errorf("ping: %w", err), db.Close())
	}
	return db, nil
}

// Start returns at once: the clients are ready after Init.
func (m *Manager) Start(context.Context, func()) error { return nil }

// Stop closes every client; GetClient returns ErrClientNotReady from now on.
// database/sql waits for running queries, so stop the transports first by
// registering the manager before them.
func (m *Manager) Stop(context.Context) error {
	m.mu.Lock()
	clients := m.clients
	m.clients, m.drivers, m.ready = nil, nil, false
	m.mu.Unlock()
	if err := closeAll(clients); err != nil {
		return fmt.Errorf("sqldb %s: %w", m.section, err)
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
		if err := ping(ctx, clients[name]); err != nil {
			errs = append(errs, fmt.Errorf("client %q: %w", name, err))
		}
	}
	return errors.Join(errs...)
}

// ping pings db and pings again while it gets driver.ErrBadConn, at most
// once per idle connection plus one. database/sql retries a query on a dead
// pooled connection but not a ping, so without this a database restart
// reports one unhealthy check per stale connection although a new one
// works.
func ping(ctx context.Context, db *sql.DB) error {
	attempts := db.Stats().Idle + 1
	var err error
	for range attempts {
		if err = db.PingContext(ctx); !errors.Is(err, driver.ErrBadConn) {
			break
		}
	}
	if err != nil {
		return fmt.Errorf("ping: %w", err)
	}
	return nil
}

// Client returns the client of that name. It fails with ErrClientNotReady
// before Init has succeeded and after Stop, and with ErrClientNotFound for a
// name that is not configured.
func (m *Manager) Client(name string) (*sql.DB, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if !m.ready {
		return nil, fmt.Errorf("%w: %q", ErrClientNotReady, name)
	}
	db, ok := m.clients[name]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrClientNotFound, name)
	}
	return db, nil
}

func closeAll(clients map[string]*sql.DB) error {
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
func GetClient(name string) (*sql.DB, error) {
	m := defaultManager.Load()
	if m == nil {
		return nil, ErrManagerNotInstalled
	}
	return m.Client(name)
}

// ReplaceDefault makes m the default manager (nil uninstalls it) and returns
// a function that restores the previous one, for tests:
//
//	t.Cleanup(sqldb.ReplaceDefault(sqldb.NewManager(sqldb.WithConfig(cfg))))
//
// Tests that replace the default manager must not run in parallel.
func ReplaceDefault(m *Manager) (restore func()) {
	prev := defaultManager.Swap(m)
	return func() { defaultManager.Store(prev) }
}
