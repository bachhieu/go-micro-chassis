package outbox

import (
	"errors"
	"fmt"
	"regexp"
	"time"
)

// Section holds one outbox per key: outbox.<name>.
const Section = "outbox"

// tableName is what may be written into the SQL: an identifier, with the schema
// before it or not.
var tableName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)?$`)

// Config is the section of an outbox.
type Config struct {
	// SQLClient is the sqldb client of the database that has the table, such as
	// "master". It is required.
	SQLClient string `koanf:"sql_client"`
	// Table is the name of the table.
	Table string `koanf:"table"`
	// PollInterval is how long to wait before looking for new messages, once all
	// are sent.
	PollInterval time.Duration `koanf:"poll_interval"`
	// BatchSize is how many messages are sent in one transaction. That many may
	// arrive twice after a crash.
	BatchSize int `koanf:"batch_size"`
	// PublishTimeout bounds the sending of one message.
	PublishTimeout time.Duration `koanf:"publish_timeout"`
	// GiveUpAfter sets a message aside that could not be sent for this long: it
	// stays in the table with failed_at set.
	GiveUpAfter time.Duration `koanf:"give_up_after"`
	// Keep is how long a sent message stays in the table, with sent_at set, to look
	// into a problem. 0 deletes it once it is sent; more needs the column sent_at.
	Keep time.Duration `koanf:"keep"`
}

// DefaultConfig returns the settings used when the config sets nothing.
func DefaultConfig() Config {
	return Config{
		Table:          "outbox",
		PollInterval:   time.Second,
		BatchSize:      100,
		PublishTimeout: 10 * time.Second,
		GiveUpAfter:    24 * time.Hour,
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
	if c.PollInterval <= 0 || c.PublishTimeout <= 0 || c.GiveUpAfter <= 0 {
		errs = append(errs, errors.New("poll_interval, publish_timeout and give_up_after must be > 0"))
	}
	if c.Keep < 0 {
		errs = append(errs, errors.New("keep must be >= 0"))
	}
	if c.BatchSize < 1 || c.BatchSize > 1000 {
		errs = append(errs, errors.New("batch_size must be 1 to 1000"))
	}
	return errors.Join(errs...)
}
