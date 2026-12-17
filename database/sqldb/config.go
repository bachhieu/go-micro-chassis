package sqldb

import (
	"errors"
	"fmt"
	"time"

	"github.com/bachhieu/go-micro-chassis/config"
)

// DefaultSection is the config section of the default manager. It holds one
// entry per client, keyed by its name: sql.master, sql.replica, ...
const DefaultSection = "sql"

// Drivers of ClientConfig.Driver.
const (
	// DriverPostgres is PostgreSQL through pgx (github.com/jackc/pgx/v5/stdlib).
	DriverPostgres = "postgres"
	// DriverMySQL is MySQL or MariaDB through github.com/go-sql-driver/mysql.
	DriverMySQL = "mysql"
)

// sqlDrivers maps ClientConfig.Driver to the registered database/sql driver.
var sqlDrivers = map[string]string{DriverPostgres: "pgx", DriverMySQL: "mysql"}

// Config is the config section of a manager.
type Config struct {
	// Clients holds one entry per client, keyed by the name given to
	// GetClient. The names are the keys of the section itself.
	Clients map[string]ClientConfig `koanf:",remain"`
}

// ClientConfig is the config of one client: a database/sql pool.
type ClientConfig struct {
	// Driver is the database: DriverPostgres or DriverMySQL.
	Driver string `koanf:"driver"`
	// DSN is the connection string in the driver's format:
	// postgres://user:pass@host:5432/db (or key=value) for postgres,
	// user:pass@tcp(host:3306)/db?parseTime=true for mysql. It holds the
	// password, so it is a config.Secret; give it as a reference such as
	// ${env:ORDERS_DB_DSN}.
	DSN config.Secret `koanf:"dsn"`
	// MaxOpenConns limits open connections; 0 means no limit.
	MaxOpenConns int `koanf:"max_open_conns"`
	// MaxIdleConns limits idle connections kept in the pool; 0 keeps none.
	MaxIdleConns int `koanf:"max_idle_conns"`
	// ConnMaxLifetime closes connections older than this; 0 means no limit.
	ConnMaxLifetime time.Duration `koanf:"conn_max_lifetime"`
	// ConnMaxIdleTime closes connections idle longer than this; 0 means no
	// limit.
	ConnMaxIdleTime time.Duration `koanf:"conn_max_idle_time"`
	// ConnectTimeout bounds the first ping in Init.
	ConnectTimeout time.Duration `koanf:"connect_timeout"`
	// SlowThreshold logs a statement that took this long or longer at warn
	// level, with its text but not its arguments; 0 turns it off.
	SlowThreshold time.Duration `koanf:"slow_threshold"`
}

// DefaultClientConfig returns the values a client gets for the keys its
// section does not set: 10 open and 5 idle connections, a 30m lifetime, a
// 5m idle time, a 5s connect timeout and a 400ms slow threshold.
func DefaultClientConfig() ClientConfig {
	return ClientConfig{
		MaxOpenConns:    10,
		MaxIdleConns:    5,
		ConnMaxLifetime: 30 * time.Minute,
		ConnMaxIdleTime: 5 * time.Minute,
		ConnectTimeout:  5 * time.Second,
		SlowThreshold:   400 * time.Millisecond,
	}
}

// Validate reports an unknown driver, a missing DSN, a negative limit or
// more idle than open connections.
func (c ClientConfig) Validate() error {
	var errs []error
	if _, ok := sqlDrivers[c.Driver]; !ok {
		errs = append(errs, fmt.Errorf("driver must be %q or %q", DriverPostgres, DriverMySQL))
	}
	if c.DSN == "" {
		errs = append(errs, errors.New("dsn is required"))
	}
	if c.MaxOpenConns < 0 || c.MaxIdleConns < 0 {
		errs = append(errs, errors.New("max_open_conns and max_idle_conns must be >= 0"))
	}
	if c.MaxOpenConns > 0 && c.MaxIdleConns > c.MaxOpenConns {
		errs = append(errs, fmt.Errorf("max_idle_conns (%d) must be <= max_open_conns (%d)", c.MaxIdleConns, c.MaxOpenConns))
	}
	if c.ConnMaxLifetime < 0 || c.ConnMaxIdleTime < 0 {
		errs = append(errs, errors.New("conn_max_lifetime and conn_max_idle_time must be >= 0"))
	}
	if c.ConnectTimeout <= 0 {
		errs = append(errs, errors.New("connect_timeout must be > 0"))
	}
	if c.SlowThreshold < 0 {
		errs = append(errs, errors.New("slow_threshold must be >= 0"))
	}
	return errors.Join(errs...)
}

// Validate reports a config without clients or with an invalid client.
func (c Config) Validate() error {
	if len(c.Clients) == 0 {
		return errors.New("no clients configured")
	}
	var errs []error
	for _, name := range sortedNames(c.Clients) {
		if name == "" {
			errs = append(errs, errors.New("client name is empty"))
			continue
		}
		if err := c.Clients[name].Validate(); err != nil {
			errs = append(errs, fmt.Errorf("client %q: %w", name, err))
		}
	}
	return errors.Join(errs...)
}

// load reads section: the client names first, then each client over
// DefaultClientConfig, so a client gets the defaults for the keys it omits
// and an unknown key fails.
func load(section string) (Config, error) {
	var names struct {
		Clients map[string]any `koanf:",remain"`
	}
	if err := config.UnmarshalKey(section, &names); err != nil {
		return Config{}, err
	}
	cfg := Config{Clients: make(map[string]ClientConfig, len(names.Clients))}
	for name := range names.Clients {
		c := DefaultClientConfig()
		if err := config.UnmarshalKey(section+"."+name, &c); err != nil {
			return Config{}, err
		}
		cfg.Clients[name] = c
	}
	return cfg, nil
}
