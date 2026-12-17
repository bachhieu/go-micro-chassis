package redb

import (
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/bachhieu/go-micro-chassis/config"
)

// DefaultSection is the config section of the default manager. It holds one
// entry per client, keyed by its name: redis.cache, redis.sessions, ...
const DefaultSection = "redis"

// Config is the config section of a manager.
type Config struct {
	// Clients holds one entry per client, keyed by the name given to
	// GetClient. The names are the keys of the section itself.
	Clients map[string]ClientConfig `koanf:",remain"`
}

// ClientConfig is the config of one client. One address gives a single
// node client, several addresses (or Cluster) a cluster client, and
// MasterName a Sentinel failover client whose Addrs are the sentinels.
type ClientConfig struct {
	// Addrs are host:port addresses of the node, the cluster nodes or the
	// sentinels.
	Addrs []string `koanf:"addrs"`
	// Cluster uses a cluster client even with a single address.
	Cluster bool `koanf:"cluster"`
	// MasterName is the Sentinel master name; set it to use Sentinel.
	MasterName string `koanf:"master_name"`
	// Username is the ACL user; empty means "default".
	Username string `koanf:"username"`
	// Password is the ACL or requirepass password; give it as a reference
	// such as ${env:REDIS_PASSWORD}.
	Password config.Secret `koanf:"password"`
	// DB is the database number of a single node or Sentinel client.
	DB int `koanf:"db"`
	// PoolSize is the maximum number of connections per node; 0 means
	// go-redis' default, 10 per GOMAXPROCS.
	PoolSize int `koanf:"pool_size"`
	// MinIdleConns keeps this many idle connections open per node.
	MinIdleConns int `koanf:"min_idle_conns"`
	// DialTimeout bounds opening a connection.
	DialTimeout time.Duration `koanf:"dial_timeout"`
	// ReadTimeout and WriteTimeout bound one socket read or write.
	ReadTimeout  time.Duration `koanf:"read_timeout"`
	WriteTimeout time.Duration `koanf:"write_timeout"`
	// ConnectTimeout bounds the first ping in Init.
	ConnectTimeout time.Duration `koanf:"connect_timeout"`
}

// DefaultClientConfig returns the values a client gets for the keys its
// section does not set: a 5s dial timeout, 3s read and write timeouts and
// a 5s connect timeout.
func DefaultClientConfig() ClientConfig {
	return ClientConfig{
		DialTimeout:    5 * time.Second,
		ReadTimeout:    3 * time.Second,
		WriteTimeout:   3 * time.Second,
		ConnectTimeout: 5 * time.Second,
	}
}

// Validate reports a missing address, a negative number or timeout, or a
// database number on a cluster client.
func (c ClientConfig) Validate() error {
	var errs []error
	if len(c.Addrs) == 0 {
		errs = append(errs, errors.New("addrs is required"))
	}
	if c.DB < 0 || c.PoolSize < 0 || c.MinIdleConns < 0 {
		errs = append(errs, errors.New("db, pool_size and min_idle_conns must be >= 0"))
	}
	if c.DB != 0 && c.MasterName == "" && (c.Cluster || len(c.Addrs) > 1) {
		errs = append(errs, errors.New("db must be 0 for a cluster client"))
	}
	if c.DialTimeout < 0 || c.ReadTimeout < 0 || c.WriteTimeout < 0 {
		errs = append(errs, errors.New("dial_timeout, read_timeout and write_timeout must be >= 0"))
	}
	if c.ConnectTimeout <= 0 {
		errs = append(errs, errors.New("connect_timeout must be > 0"))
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

// options maps c to go-redis options.
func (c ClientConfig) options() *redis.UniversalOptions {
	return &redis.UniversalOptions{
		Addrs:         c.Addrs,
		IsClusterMode: c.Cluster,
		MasterName:    c.MasterName,
		Username:      c.Username,
		Password:      c.Password.Reveal(),
		DB:            c.DB,
		PoolSize:      c.PoolSize,
		MinIdleConns:  c.MinIdleConns,
		DialTimeout:   c.DialTimeout,
		ReadTimeout:   c.ReadTimeout,
		WriteTimeout:  c.WriteTimeout,
	}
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
