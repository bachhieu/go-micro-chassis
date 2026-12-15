//go:build integration

package sqldb

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"testing/fstest"
)

// migrationEnv is one driver's database with a migrations table and a data
// table of its own, dropped at cleanup.
type migrationEnv struct {
	d     integrationDriver
	dsn   string
	table string // migrations table
	data  string // table the migrations create
}

func newMigrationEnv(t *testing.T, d integrationDriver) *migrationEnv {
	t.Helper()
	e := &migrationEnv{d: d, dsn: integrationDSN(t, d), table: uniqueName(t), data: uniqueName(t)}
	t.Cleanup(func() {
		m := e.manager(t)
		db, _ := m.Client("main")
		for _, table := range []string{e.data, e.table} {
			if _, err := db.ExecContext(context.Background(), "DROP TABLE IF EXISTS "+table); err != nil {
				t.Errorf("drop %s: %v", table, err)
			}
		}
	})
	return e
}

// manager returns an initialized manager on the env's tables, stopped at
// cleanup.
func (e *migrationEnv) manager(t *testing.T, opts ...Option) *Manager {
	t.Helper()
	m, err := e.tryManager(t, opts...)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func (e *migrationEnv) tryManager(t *testing.T, opts ...Option) (*Manager, error) {
	t.Helper()
	m := NewManager(append([]Option{WithConfig(integrationConfig(e.d.driver, e.dsn))}, opts...)...)
	m.table = e.table
	if err := m.Init(context.Background()); err != nil {
		return nil, err
	}
	t.Cleanup(func() { _ = m.Stop(context.Background()) })
	return m, nil
}

func (e *migrationEnv) migrator(t *testing.T, m *Manager, fsys fstest.MapFS) *Migrator {
	t.Helper()
	g, err := m.Migrator("main", fsys)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func sqlFile(body string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(body)} }

func TestIntegrationMigrateUp(t *testing.T) {
	for _, d := range integrationDrivers {
		t.Run(d.driver, func(t *testing.T) {
			e := newMigrationEnv(t, d)
			ctx := context.Background()
			m := e.manager(t)
			fsys := fstest.MapFS{
				"migrations/0001_create.up.sql":     sqlFile("CREATE TABLE " + e.data + " (id INT PRIMARY KEY)"),
				"migrations/0003_add_status.up.sql": sqlFile("ALTER TABLE " + e.data + " ADD COLUMN status VARCHAR(20)"),
			}
			g := e.migrator(t, m, fsys)

			if v, err := g.Version(ctx); err != nil || v != 0 {
				t.Fatalf("Version before Up = %d, %v; want 0", v, err)
			}
			done, err := g.Up(ctx)
			if err != nil || len(done) != 2 {
				t.Fatalf("Up = %v, %v; want 2 migrations", done, err)
			}
			if v, err := g.Version(ctx); err != nil || v != 3 {
				t.Fatalf("Version after Up = %d, %v; want 3", v, err)
			}
			if done, err := g.Up(ctx); err != nil || len(done) != 0 {
				t.Fatalf("second Up = %v, %v; want nothing to apply", done, err)
			}
			db, _ := m.Client("main")
			insert := fmt.Sprintf("INSERT INTO %s (id, status) VALUES (%s, %s)", e.data, d.placeholder(1), d.placeholder(2))
			if _, err := db.ExecContext(ctx, insert, 1, "new"); err != nil {
				t.Fatalf("insert into the migrated table: %v", err)
			}

			// A migration older than the applied version 3 is refused.
			fsys["migrations/0002_index.up.sql"] = sqlFile("CREATE INDEX " + e.data + "_status ON " + e.data + " (status)")
			if _, err := e.migrator(t, m, fsys).Up(ctx); !errors.Is(err, ErrOutOfOrderMigration) {
				t.Fatalf("Up with an older pending migration = %v, want ErrOutOfOrderMigration", err)
			}
			status, err := e.migrator(t, m, fsys).Status(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var applied []bool
			for _, s := range status {
				applied = append(applied, s.Applied)
			}
			if fmt.Sprint(applied) != "[true false true]" {
				t.Errorf("Status applied = %v, want [true false true]", applied)
			}
		})
	}
}

func TestIntegrationMinSchemaVersion(t *testing.T) {
	for _, d := range integrationDrivers {
		t.Run(d.driver, func(t *testing.T) {
			e := newMigrationEnv(t, d)
			// No migrations table yet: version 0.
			if _, err := e.tryManager(t, WithMinSchemaVersion("main", 1)); !errors.Is(err, ErrSchemaTooOld) {
				t.Fatalf("Init before any migration = %v, want ErrSchemaTooOld", err)
			}
			m := e.manager(t)
			fsys := fstest.MapFS{"0001_create.up.sql": sqlFile("CREATE TABLE " + e.data + " (id INT)")}
			if _, err := e.migrator(t, m, fsys).Up(context.Background()); err != nil {
				t.Fatal(err)
			}
			if _, err := e.tryManager(t, WithMinSchemaVersion("main", 1)); err != nil {
				t.Fatalf("Init at version 1 needing 1 = %v", err)
			}
			if _, err := e.tryManager(t, WithMinSchemaVersion("main", 2)); !errors.Is(err, ErrSchemaTooOld) {
				t.Fatalf("Init at version 1 needing 2 = %v, want ErrSchemaTooOld", err)
			}
		})
	}
}

func TestIntegrationFailedMigrationStopsUp(t *testing.T) {
	for _, d := range integrationDrivers {
		t.Run(d.driver, func(t *testing.T) {
			e := newMigrationEnv(t, d)
			ctx := context.Background()
			g := e.migrator(t, e.manager(t), fstest.MapFS{
				"0001_create.up.sql": sqlFile("CREATE TABLE " + e.data + " (id INT)"),
				"0002_broken.up.sql": sqlFile("CREATE TABLE " + e.data + "_broken ("),
				"0003_never.up.sql":  sqlFile("ALTER TABLE " + e.data + " ADD COLUMN never INT"),
			})
			done, err := g.Up(ctx)
			if err == nil || len(done) != 1 || done[0].Version != 1 {
				t.Fatalf("Up = %v, %v; want version 1 applied, then an error", done, err)
			}
			if v, err := g.Version(ctx); err != nil || v != 1 {
				t.Fatalf("Version = %d, %v; want 1", v, err)
			}
		})
	}
}

func TestIntegrationConcurrentUpAppliesOnce(t *testing.T) {
	sleep := map[string]string{DriverPostgres: "SELECT pg_sleep(0.3)", DriverMySQL: "DO SLEEP(0.3)"}
	for _, d := range integrationDrivers {
		t.Run(d.driver, func(t *testing.T) {
			e := newMigrationEnv(t, d)
			fsys := fstest.MapFS{
				"0001_slow.up.sql":   sqlFile(sleep[d.driver]),
				"0002_create.up.sql": sqlFile("CREATE TABLE " + e.data + " (id INT)"),
			}
			var (
				wg    sync.WaitGroup
				mu    sync.Mutex
				total int
				errs  []error
			)
			for range 3 { // three replicas of a migrate job
				g := e.migrator(t, e.manager(t), fsys)
				wg.Go(func() {
					done, err := g.Up(context.Background())
					mu.Lock()
					defer mu.Unlock()
					total += len(done)
					if err != nil {
						errs = append(errs, err)
					}
				})
			}
			wg.Wait()
			if len(errs) > 0 || total != 2 {
				t.Fatalf("concurrent Up applied %d migrations with errors %v, want 2 and none", total, errs)
			}
		})
	}
}
