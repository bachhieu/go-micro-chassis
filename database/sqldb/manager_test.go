package sqldb

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/app/health"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/config"
)

func TestMain(m *testing.M) { chassistest.VerifyTestMain(m) }

// fakeDriver is a database/sql driver whose connections ping with the error
// set for their DSN, so tests run without a database.
type fakeDriver struct {
	mu     sync.Mutex
	errs   map[string]error // guarded by mu: ping error per DSN
	closed atomic.Int64     // closed connections
	delay  atomic.Int64     // how long ExecContext takes
	epoch  atomic.Int64     // connections opened before the current epoch are dead
}

var driverSeq atomic.Int64

// newFakeDriver registers a fake driver and returns it with its name.
func newFakeDriver(t *testing.T) (*fakeDriver, string) {
	t.Helper()
	d := &fakeDriver{errs: map[string]error{}}
	name := fmt.Sprintf("fake-%d", driverSeq.Add(1))
	sql.Register(name, d)
	return d, name
}

func (d *fakeDriver) setErr(dsn string, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.errs[dsn] = err
}

func (d *fakeDriver) Open(dsn string) (driver.Conn, error) {
	return &fakeConn{d: d, dsn: dsn, epoch: d.epoch.Load()}, nil
}

// killAll makes every open connection dead, as a database restart does.
func (d *fakeDriver) killAll() { d.epoch.Add(1) }

type fakeConn struct {
	d     *fakeDriver
	dsn   string
	epoch int64
}

func (c *fakeConn) Ping(context.Context) error {
	c.d.mu.Lock()
	defer c.d.mu.Unlock()
	if err := c.d.errs[c.dsn]; err != nil || c.epoch < c.d.epoch.Load() {
		return driver.ErrBadConn // database/sql retries, then reports it
	}
	return nil
}

func (c *fakeConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("not supported") }
func (c *fakeConn) Close() error                        { c.d.closed.Add(1); return nil }
func (c *fakeConn) Begin() (driver.Tx, error)           { return nil, errors.New("not supported") }

// ExecContext succeeds after the delay of the driver, so tests can trace a query.
func (c *fakeConn) ExecContext(context.Context, string, []driver.NamedValue) (driver.Result, error) {
	time.Sleep(time.Duration(c.d.delay.Load()))
	return driver.RowsAffected(1), nil
}

// newTestManager returns a manager on a fake driver.
func newTestManager(t *testing.T, opts ...Option) (*Manager, *fakeDriver) {
	t.Helper()
	d, name := newFakeDriver(t)
	m := NewManager(opts...)
	m.driver = name
	return m, d
}

func clients(names ...string) Config {
	cfg := Config{Clients: map[string]ClientConfig{}}
	for _, n := range names {
		c := DefaultClientConfig()
		c.Driver = DriverPostgres
		c.DSN = config.Secret("dsn-" + n)
		cfg.Clients[n] = c
	}
	return cfg
}

func TestInitReadsClientsWithDefaults(t *testing.T) {
	c, err := config.New(config.WithOverrides(map[string]any{
		"sql.clients.master.driver":         "postgres",
		"sql.clients.master.dsn":            "dsn-master",
		"sql.clients.master.max_open_conns": 3,
		"sql.clients.master.max_idle_conns": 2,
		"sql.clients.replica.driver":        "mysql",
		"sql.clients.replica.dsn":           "dsn-replica",
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(config.ReplaceCfg(c))

	m, _ := newTestManager(t)
	if err := m.Init(context.Background()); err != nil {
		t.Fatalf("Init: %v", err)
	}
	t.Cleanup(func() { _ = m.Stop(context.Background()) })

	for name, want := range map[string]int{"master": 3, "replica": DefaultClientConfig().MaxOpenConns} {
		db, err := m.Client(name)
		if err != nil {
			t.Fatalf("Client(%q): %v", name, err)
		}
		if got := db.Stats().MaxOpenConnections; got != want {
			t.Errorf("%s MaxOpenConnections = %d, want %d", name, got, want)
		}
	}
}

func TestInitRejectsInvalidConfig(t *testing.T) {
	tests := []struct {
		name      string
		overrides map[string]any
		want      string
	}{
		{"no clients", map[string]any{"other.key": 1}, "no clients configured"},
		{"unknown section key", map[string]any{"sql.other": 1}, "invalid keys: other"},
		{"missing dsn", map[string]any{"sql.clients.master.driver": "mysql"}, "dsn is required"},
		{"unknown driver", map[string]any{"sql.clients.master.driver": "oracle", "sql.clients.master.dsn": "x"}, "driver must be"},
		{"missing driver", map[string]any{"sql.clients.master.dsn": "x"}, "driver must be"},
		{"idle above open", map[string]any{"sql.clients.master.driver": "postgres", "sql.clients.master.dsn": "x", "sql.clients.master.max_open_conns": 1, "sql.clients.master.max_idle_conns": 2}, "max_idle_conns (2)"},
		{"unknown key", map[string]any{"sql.clients.master.driver": "postgres", "sql.clients.master.dsn": "x", "sql.clients.master.max_conns": 2}, "max_conns"},
		{"zero connect timeout", map[string]any{"sql.clients.master.driver": "postgres", "sql.clients.master.dsn": "x", "sql.clients.master.connect_timeout": "0s"}, "connect_timeout"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := config.New(config.WithOverrides(tt.overrides))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(config.ReplaceCfg(c))
			m, _ := newTestManager(t)
			err = m.Init(context.Background())
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Init error = %v, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestInitWithoutConfigFails(t *testing.T) {
	t.Cleanup(config.ReplaceCfg(nil))
	m, _ := newTestManager(t)
	if err := m.Init(context.Background()); err == nil || !strings.Contains(err.Error(), "no clients configured") {
		t.Fatalf("Init error = %v, want no clients configured", err)
	}
}

func TestInitFailureClosesOpenedClients(t *testing.T) {
	t.Parallel()
	m, d := newTestManager(t, WithConfig(clients("a", "b")))
	d.setErr("dsn-b", errors.New("refused"))

	err := m.Init(context.Background())
	if err == nil || !strings.Contains(err.Error(), `client "b": ping`) {
		t.Fatalf("Init error = %v, want ping failure of client b", err)
	}
	if d.closed.Load() == 0 {
		t.Error("connection of client a was not closed")
	}
	if _, err := m.Client("a"); !errors.Is(err, ErrClientNotReady) {
		t.Errorf("Client after failed Init = %v, want ErrClientNotReady", err)
	}
}

func TestPingErrorDoesNotLeakPassword(t *testing.T) {
	t.Parallel()
	// Each DSN fails while parsing, before any network I/O.
	tests := []struct{ driver, dsn string }{
		{DriverPostgres, "postgres://app:hunter2@db.invalid:notaport/orders"},
		{DriverMySQL, "app:hunter2@tcp(db.invalid:3306)orders"},
	}
	for _, tt := range tests {
		t.Run(tt.driver, func(t *testing.T) {
			t.Parallel()
			c := DefaultClientConfig()
			c.Driver, c.DSN = tt.driver, config.Secret(tt.dsn)
			m := NewManager(WithConfig(Config{Clients: map[string]ClientConfig{"master": c}}))
			err := m.Init(context.Background())
			if err == nil {
				t.Fatal("Init succeeded, want a parse error")
			}
			if strings.Contains(err.Error(), "hunter2") {
				t.Fatalf("error leaks the password: %v", err)
			}
		})
	}
}

func TestClientLifecycleErrors(t *testing.T) {
	t.Parallel()
	m, _ := newTestManager(t, WithConfig(clients("master")))

	if _, err := m.Client("master"); !errors.Is(err, ErrClientNotReady) {
		t.Fatalf("before Init: %v, want ErrClientNotReady", err)
	}
	if err := m.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Client("master"); err != nil {
		t.Fatalf("after Init: %v", err)
	}
	if _, err := m.Client("replica"); !errors.Is(err, ErrClientNotFound) {
		t.Fatalf("unknown name: %v, want ErrClientNotFound", err)
	}
	if err := m.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Client("master"); !errors.Is(err, ErrClientNotReady) {
		t.Fatalf("after Stop: %v, want ErrClientNotReady", err)
	}
	if err := m.Stop(context.Background()); err != nil {
		t.Fatalf("second Stop: %v", err)
	}
}

func TestCheckReportsFailingClient(t *testing.T) {
	t.Parallel()
	m, d := newTestManager(t, WithConfig(clients("master", "replica")))
	if err := m.Check(context.Background()); !errors.Is(err, ErrClientNotReady) {
		t.Fatalf("Check before Init = %v, want ErrClientNotReady", err)
	}
	if err := m.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Stop(context.Background()) })
	if err := m.Check(context.Background()); err != nil {
		t.Fatalf("Check = %v, want nil", err)
	}

	d.setErr("dsn-replica", errors.New("down"))
	err := m.Check(context.Background())
	if err == nil || !strings.Contains(err.Error(), `client "replica"`) || strings.Contains(err.Error(), `client "master"`) {
		t.Fatalf("Check = %v, want only replica failing", err)
	}
}

func TestDefaultManager(t *testing.T) {
	t.Cleanup(ReplaceDefault(nil))

	if _, err := GetClient("master"); !errors.Is(err, ErrManagerNotInstalled) {
		t.Fatalf("GetClient before install = %v, want ErrManagerNotInstalled", err)
	}
	m, err := InstallClientManager(WithConfig(clients("master")))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := InstallClientManager(); !errors.Is(err, ErrManagerAlreadyInstalled) {
		t.Fatalf("second install = %v, want ErrManagerAlreadyInstalled", err)
	}
	_, m.driver = newFakeDriver(t)

	a := app.Instance(app.WithName("orders"))
	if err := a.Register(m); err != nil {
		t.Fatal(err)
	}
	stop := chassistest.Start(t, a)
	db, err := GetClient("master")
	if err != nil {
		t.Fatalf("GetClient while running: %v", err)
	}
	if err := db.PingContext(context.Background()); err != nil {
		t.Fatalf("ping: %v", err)
	}
	if r := a.Health(context.Background()); r.Status != health.StatusHealthy {
		t.Errorf("health = %+v, want healthy", r)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if _, err := GetClient("master"); !errors.Is(err, ErrClientNotReady) {
		t.Fatalf("GetClient after shutdown = %v, want ErrClientNotReady", err)
	}
}

func TestCheckReplacesDeadPooledConnections(t *testing.T) {
	t.Parallel()
	m, d := newTestManager(t, WithConfig(clients("master")))
	ctx := context.Background()
	if err := m.Init(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Stop(context.Background()) })
	db, _ := m.Client("master")

	var conns []*sql.Conn // hold 3 at once so 3 stay idle in the pool
	for range 3 {
		c, err := db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
	}
	for _, c := range conns {
		_ = c.Close()
	}
	d.killAll()

	if err := m.Check(ctx); err != nil {
		t.Fatalf("Check with dead pooled connections = %v, want nil", err)
	}
}
