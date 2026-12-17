package sqldb

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/bachhieu/go-micro-chassis/logger"
)

// Migrations
//
// A migration is a file <version>_<name>.up.sql in an fs.FS, usually an
// embed.FS compiled into the service binary:
//
//	//go:embed migrations/*.sql
//	var migrations embed.FS
//
//	0001_create_orders.up.sql
//	0002_add_orders_status.up.sql
//
// Versions are positive integers, unique and applied in order. There are no
// down migrations: change the schema in backward compatible steps (expand,
// migrate the code, contract) so the running version keeps working while a
// new one is deployed, and fix a bad migration with a new one.
//
// Migrations run as a separate step of the deploy (a "migrate up"
// subcommand of the same binary, a Kubernetes Job), never in Init: replicas
// starting together would race, and a rollback of the code would be tied to
// the schema. The service checks at startup that the schema is recent
// enough with WithMinSchemaVersion.
//
// On PostgreSQL each migration runs in a transaction with its version row,
// so a failed migration leaves no trace. MySQL commits DDL implicitly: a
// failed migration can be half applied and is not recorded, so keep one DDL
// statement per file. A MySQL file with several statements needs
// multiStatements=true in the DSN.

// MigrationsTable records the applied migrations.
const MigrationsTable = "schema_migrations"

// Errors returned (wrapped) by Migrator and WithMinSchemaVersion. Match them
// with errors.Is.
var (
	// ErrInvalidMigration means a migration file is misnamed, empty or
	// shares its version with another one.
	ErrInvalidMigration = errors.New("sqldb: invalid migration")
	// ErrOutOfOrderMigration means a pending migration has a lower version
	// than one already applied.
	ErrOutOfOrderMigration = errors.New("sqldb: migration out of order")
	// ErrSchemaTooOld means the database has not been migrated to the
	// version the service needs.
	ErrSchemaTooOld = errors.New("sqldb: schema version too old")
)

// Migration is one migration file.
type Migration struct {
	Version int64
	Name    string
	SQL     string
}

// MigrationStatus is a migration and whether it is applied.
type MigrationStatus struct {
	Migration
	Applied bool
}

// Migrator applies the migrations of one client. Get it with
// Manager.Migrator.
type Migrator struct {
	db         *sql.DB
	dialect    dialect
	table      string
	migrations []Migration
}

// dialect holds the SQL that differs between drivers. %[1]s is the table.
type dialect struct {
	createTable   string
	tableExists   string // one parameter: the table name
	insert        string // two parameters: version, name
	lock, unlock  string
	transactional bool // DDL can run in a transaction
}

var dialects = map[string]dialect{
	DriverPostgres: {
		createTable: `CREATE TABLE IF NOT EXISTS %[1]s (
	version BIGINT PRIMARY KEY,
	name TEXT NOT NULL,
	applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
)`,
		tableExists:   `SELECT count(*) FROM information_schema.tables WHERE table_schema = current_schema() AND table_name = $1`,
		insert:        `INSERT INTO %[1]s (version, name) VALUES ($1, $2)`,
		lock:          `SELECT pg_advisory_lock(hashtext('%[1]s'))`,
		unlock:        `SELECT pg_advisory_unlock(hashtext('%[1]s'))`,
		transactional: true,
	},
	DriverMySQL: {
		createTable: `CREATE TABLE IF NOT EXISTS %[1]s (
	version BIGINT PRIMARY KEY,
	name VARCHAR(255) NOT NULL,
	applied_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
)`,
		tableExists: `SELECT count(*) FROM information_schema.tables WHERE table_schema = DATABASE() AND table_name = ?`,
		insert:      `INSERT INTO %[1]s (version, name) VALUES (?, ?)`,
		// GET_LOCK is server wide: the database name keeps two databases on
		// one server apart. -1 waits until ctx is cancelled.
		lock:   `SELECT GET_LOCK(CONCAT(DATABASE(), '.%[1]s'), -1)`,
		unlock: `SELECT RELEASE_LOCK(CONCAT(DATABASE(), '.%[1]s'))`,
	},
}

var migrationFile = regexp.MustCompile(`^(\d+)_([A-Za-z0-9_\-]+)\.up\.sql$`)

// readMigrations returns the migrations of fsys sorted by version. Files
// that do not end in .sql are ignored; a .sql file must be a migration.
func readMigrations(fsys fs.FS) ([]Migration, error) {
	var migrations []Migration
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path.Ext(p) != ".sql" {
			return err
		}
		m := migrationFile.FindStringSubmatch(d.Name())
		if m == nil {
			return fmt.Errorf("%w: %s: want <version>_<name>.up.sql", ErrInvalidMigration, p)
		}
		version, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil || version < 1 {
			return fmt.Errorf("%w: %s: version must be a positive integer", ErrInvalidMigration, p)
		}
		body, err := fs.ReadFile(fsys, p)
		if err != nil {
			return fmt.Errorf("read migration %s: %w", p, err)
		}
		if len(body) == 0 {
			return fmt.Errorf("%w: %s: empty", ErrInvalidMigration, p)
		}
		migrations = append(migrations, Migration{Version: version, Name: m[2], SQL: string(body)})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read migrations: %w", err)
	}
	slices.SortFunc(migrations, func(a, b Migration) int { return cmp.Compare(a.Version, b.Version) })
	for i := 1; i < len(migrations); i++ {
		if migrations[i].Version == migrations[i-1].Version {
			return nil, fmt.Errorf("%w: version %d is used twice", ErrInvalidMigration, migrations[i].Version)
		}
	}
	return migrations, nil
}

// Migrator returns a migrator for the client of that name with the
// migrations of fsys. The manager must be initialized: in a migrate
// subcommand, call Init (without WithMinSchemaVersion) and Stop around it.
func (m *Manager) Migrator(name string, fsys fs.FS) (*Migrator, error) {
	db, err := m.Client(name)
	if err != nil {
		return nil, err
	}
	migrations, err := readMigrations(fsys)
	if err != nil {
		return nil, err
	}
	return &Migrator{
		db:         db,
		dialect:    dialects[m.clientDriver(name)],
		table:      m.migrationsTable(),
		migrations: migrations,
	}, nil
}

// Up applies the pending migrations in order and returns them. It holds a
// database lock meanwhile, so concurrent runs apply each migration once. It
// stops at the first failure, and fails with ErrOutOfOrderMigration before
// applying anything if a pending migration is older than the latest applied
// one.
func (g *Migrator) Up(ctx context.Context) ([]Migration, error) {
	conn, err := g.db.Conn(ctx)
	if err != nil {
		return nil, fmt.Errorf("migrate: %w", err)
	}
	defer conn.Close()

	if _, err := conn.ExecContext(ctx, g.sql(g.dialect.lock)); err != nil {
		return nil, fmt.Errorf("migrate: lock: %w", err)
	}
	defer func() {
		// The lock goes with the connection if this fails.
		_, _ = conn.ExecContext(context.WithoutCancel(ctx), g.sql(g.dialect.unlock))
	}()

	if _, err := conn.ExecContext(ctx, g.sql(g.dialect.createTable)); err != nil {
		return nil, fmt.Errorf("migrate: create %s: %w", g.table, err)
	}
	applied, err := appliedVersions(ctx, conn, g.table)
	if err != nil {
		return nil, err
	}
	pending := g.pending(applied)
	if latest := maxVersion(applied); len(pending) > 0 && pending[0].Version < latest {
		return nil, fmt.Errorf("%w: %d_%s is older than the applied version %d", ErrOutOfOrderMigration, pending[0].Version, pending[0].Name, latest)
	}

	var done []Migration
	for _, mg := range pending {
		start := time.Now()
		if err := g.apply(ctx, conn, mg); err != nil {
			return done, fmt.Errorf("migrate: %d_%s: %w", mg.Version, mg.Name, err)
		}
		logger.Info(ctx, "migration applied", "migration_version", mg.Version, "name", mg.Name, "duration", time.Since(start))
		done = append(done, mg)
	}
	return done, nil
}

func (g *Migrator) apply(ctx context.Context, conn *sql.Conn, mg Migration) error {
	if !g.dialect.transactional {
		if _, err := conn.ExecContext(ctx, mg.SQL); err != nil {
			return fmt.Errorf("exec: %w", err)
		}
		if _, err := conn.ExecContext(ctx, g.sql(g.dialect.insert), mg.Version, mg.Name); err != nil {
			return fmt.Errorf("record version: %w", err)
		}
		return nil
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	if _, err := tx.ExecContext(ctx, mg.SQL); err != nil {
		return errors.Join(fmt.Errorf("exec: %w", err), tx.Rollback())
	}
	if _, err := tx.ExecContext(ctx, g.sql(g.dialect.insert), mg.Version, mg.Name); err != nil {
		return errors.Join(fmt.Errorf("record version: %w", err), tx.Rollback())
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

// Status returns every migration of the migrator and whether it is applied.
func (g *Migrator) Status(ctx context.Context) ([]MigrationStatus, error) {
	applied, err := g.applied(ctx)
	if err != nil {
		return nil, err
	}
	status := make([]MigrationStatus, 0, len(g.migrations))
	for _, mg := range g.migrations {
		_, ok := applied[mg.Version]
		status = append(status, MigrationStatus{Migration: mg, Applied: ok})
	}
	return status, nil
}

// Version returns the latest applied version, 0 if none.
func (g *Migrator) Version(ctx context.Context) (int64, error) {
	applied, err := g.applied(ctx)
	if err != nil {
		return 0, err
	}
	return maxVersion(applied), nil
}

func (g *Migrator) pending(applied map[int64]struct{}) []Migration {
	var pending []Migration
	for _, mg := range g.migrations {
		if _, ok := applied[mg.Version]; !ok {
			pending = append(pending, mg)
		}
	}
	return pending
}

// applied returns the applied versions; none when the table does not exist
// yet. It does not create the table: the service may lack the privilege.
func (g *Migrator) applied(ctx context.Context) (map[int64]struct{}, error) {
	conn, err := g.db.Conn(ctx)
	if err != nil {
		return nil, fmt.Errorf("migration status: %w", err)
	}
	defer conn.Close()
	var n int
	if err := conn.QueryRowContext(ctx, g.dialect.tableExists, g.table).Scan(&n); err != nil {
		return nil, fmt.Errorf("migration status: %w", err)
	}
	if n == 0 {
		return map[int64]struct{}{}, nil
	}
	return appliedVersions(ctx, conn, g.table)
}

func appliedVersions(ctx context.Context, conn *sql.Conn, table string) (map[int64]struct{}, error) {
	rows, err := conn.QueryContext(ctx, "SELECT version FROM "+table) //nolint:gosec // table is a constant, never input
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", table, err)
	}
	defer rows.Close()
	applied := map[int64]struct{}{}
	for rows.Next() {
		var v int64
		if err := rows.Scan(&v); err != nil {
			return nil, fmt.Errorf("read %s: %w", table, err)
		}
		applied[v] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read %s: %w", table, err)
	}
	return applied, nil
}

func maxVersion(applied map[int64]struct{}) int64 {
	var latest int64
	for v := range applied {
		latest = max(latest, v)
	}
	return latest
}

func (g *Migrator) sql(format string) string { return fmt.Sprintf(format, g.table) }
