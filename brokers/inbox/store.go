package inbox

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
)

// purgeBatch bounds the rows that one statement deletes, so that it holds no long
// lock.
const purgeBatch = 1000

// queries are the statements of one database.
type queries struct {
	probe, insert, purge string
}

// The statements, with the placeholders of PostgreSQL. {table} is the name of the
// table, {now} the time of the database and {earlier} that time minus the
// microseconds of the first parameter.
const (
	probeSQL = `SELECT count(*) FROM {table} WHERE consumer = '' AND message_id = ''`
	// A row that is already there changes nothing, and counts no row: also on
	// MySQL, unless the DSN sets clientFoundRows.
	insertPostgresSQL = `INSERT INTO {table} (consumer, message_id, handled_at) VALUES ($1, $2, {now})
ON CONFLICT (consumer, message_id) DO NOTHING`
	insertMySQLSQL = `INSERT INTO {table} (consumer, message_id, handled_at) VALUES ($1, $2, {now})
ON DUPLICATE KEY UPDATE consumer = consumer`
	purgePostgresSQL = `DELETE FROM {table} WHERE ctid IN (
	SELECT ctid FROM {table} WHERE handled_at < {earlier} AND consumer = $2 LIMIT {batch})`
	// The placeholders of MySQL go by their place: keep comes first.
	purgeMySQLSQL = `DELETE FROM {table} WHERE handled_at < {earlier} AND consumer = $2 LIMIT {batch}`
)

// newQueries returns the statements for the database that answered version to
// SELECT version().
func newQueries(version, table string) queries {
	batch := strconv.Itoa(purgeBatch)
	if strings.HasPrefix(version, "PostgreSQL") {
		words := strings.NewReplacer("{table}", table, "{now}", "clock_timestamp()",
			"{earlier}", "clock_timestamp() - $1 * INTERVAL '1 microsecond'", "{batch}", batch)
		return queries{probe: words.Replace(probeSQL), insert: words.Replace(insertPostgresSQL), purge: words.Replace(purgePostgresSQL)}
	}
	words := strings.NewReplacer("{table}", table, "{now}", "UTC_TIMESTAMP(6)",
		"{earlier}", "UTC_TIMESTAMP(6) - INTERVAL ? MICROSECOND", "{batch}", batch, "$1", "?", "$2", "?")
	return queries{probe: words.Replace(probeSQL), insert: words.Replace(insertMySQLSQL), purge: words.Replace(purgeMySQLSQL)}
}

// claim adds the message within tx, and reports whether it was not there.
func (q queries) claim(ctx context.Context, tx *sql.Tx, consumer, id string) (bool, error) {
	res, err := tx.ExecContext(ctx, q.insert, consumer, id)
	if err != nil {
		return false, fmt.Errorf("insert: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("insert: %w", err)
	}
	return n == 1, nil
}

// purgeOnce deletes up to purgeBatch rows of consumer older than keep
// microseconds, and returns how many.
func (q queries) purgeOnce(ctx context.Context, db *sql.DB, consumer string, keep int64) (int64, error) {
	res, err := db.ExecContext(ctx, q.purge, keep, consumer)
	if err != nil {
		return 0, fmt.Errorf("delete: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("delete: %w", err)
	}
	return n, nil
}
