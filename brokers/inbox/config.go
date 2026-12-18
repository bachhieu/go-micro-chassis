package inbox

import (
	"errors"
	"fmt"
	"regexp"
	"time"
)

// Section holds one inbox per key: inbox.<name>.
const Section = "inbox"

// tableName is what may be written into the SQL: an identifier, with the schema
// before it or not.
var tableName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)?$`)

// Config is the section of an inbox.
type Config struct {
	// SQLClient is the sqldb client of the database that has the table, such as
	// "master". It is required.
	SQLClient string `koanf:"sql_client"`
	// Table is the name of the table. Several inboxes may share it: each row
	// carries the name of its inbox.
	Table string `koanf:"table"`
	// Keep is how long a handled message is remembered. A copy that arrives
	// later is handled again: keep it longer than the broker may deliver a
	// message again, such as the retention or the dedup window of the stream.
	Keep time.Duration `koanf:"keep"`
	// PurgeInterval is how often the messages older than keep are forgotten.
	PurgeInterval time.Duration `koanf:"purge_interval"`
}

// DefaultConfig returns the settings used when the config sets nothing.
func DefaultConfig() Config {
	return Config{
		Table:         "inbox",
		Keep:          7 * 24 * time.Hour,
		PurgeInterval: time.Hour,
	}
}

// Validate reports a config that cannot work.
func (c Config) Validate() error {
	var errs []error
	if c.SQLClient == "" {
		errs = append(errs, errors.New("sql_client is required"))
	}
	if !tableName.MatchString(c.Table) {
		errs = append(errs, fmt.Errorf("table %q is not a valid name", c.Table))
	}
	if c.Keep <= 0 || c.PurgeInterval <= 0 {
		errs = append(errs, errors.New("keep and purge_interval must be > 0"))
	}
	return errors.Join(errs...)
}
