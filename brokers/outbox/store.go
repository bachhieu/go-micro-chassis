package outbox

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bachhieu/go-micro-chassis/brokers"
)

// maxError is the length of last_error in the table.
const maxError = 500

// queries are the statements of one database.
type queries struct {
	probe, insert, lock, unlock, pick, remove, postpone, giveUp, stats string
	// purge deletes the oldest sent messages that are kept no longer: at most
	// purgeBatch of them. It is empty when the sent messages are not kept.
	purge string
}

// purgeBatch bounds the rows that one purge deletes, so that it holds no long lock.
const purgeBatch = 1000

// The statements, with the placeholders of PostgreSQL. {table} is the name of the
// table, {now} the time of the database and {later} that time plus the
// microseconds of the first parameter. {unsent} is empty, or a condition that
// leaves out the sent messages when they are kept.
const (
	probeSQL  = `SELECT count(*) FROM {table} WHERE id < 0{unsent}`
	insertSQL = `INSERT INTO {table} (message_id, topic, message_key, headers, payload, created_at, next_attempt_at)
VALUES ($1, $2, $3, $4, $5, {now}, {now})`
	// A message waits for an earlier one with the same key that failed.
	pickSQL = `SELECT id, message_id, topic, message_key, headers, payload, attempts, {age}
FROM {table} o
WHERE failed_at IS NULL{unsent} AND next_attempt_at <= {now} AND (message_key = '' OR NOT EXISTS (
	SELECT 1 FROM {table} p
	WHERE p.topic = o.topic AND p.message_key = o.message_key AND p.id < o.id
		AND p.failed_at IS NULL{unsentP} AND p.next_attempt_at > {now}))
ORDER BY id LIMIT $1`
	removeSQL   = `DELETE FROM {table} WHERE id = $1`
	markSentSQL = `UPDATE {table} SET sent_at = {now} WHERE id = $1`
	postponeSQL = `UPDATE {table} SET next_attempt_at = {later}, attempts = attempts + 1, last_error = $2 WHERE id = $3`
	giveUpSQL   = `UPDATE {table} SET failed_at = {now}, attempts = attempts + 1, last_error = $1 WHERE id = $2`
	statsSQL    = `SELECT COALESCE(SUM(CASE WHEN failed_at IS NULL{unsent} THEN 1 ELSE 0 END), 0),
	COALESCE(SUM(CASE WHEN failed_at IS NULL THEN 0 ELSE 1 END), 0),
	COALESCE(MAX(CASE WHEN failed_at IS NULL{unsent} THEN {age} END), 0)
FROM {table}`
	// The id is the order in which the messages were added, and so about the order
	// in which they were sent. {earlier} is the time of the database minus the
	// microseconds of the first parameter.
	purgePostgresSQL = `DELETE FROM {table} WHERE id IN (
	SELECT id FROM {table} WHERE sent_at < {earlier} ORDER BY id LIMIT {batch})`
	purgeMySQLSQL = `DELETE FROM {table} WHERE sent_at < {earlier} ORDER BY id LIMIT {batch}`
)

// newQueries returns the statements for the database that answered version to
// SELECT version(). keep says that sent messages stay in the table.
func newQueries(version, table string, keep bool) queries {
	postgres := strings.HasPrefix(version, "PostgreSQL")
	unsent, unsentP := "", ""
	if keep {
		unsent, unsentP = " AND sent_at IS NULL", " AND p.sent_at IS NULL"
	}
	batch := strconv.Itoa(purgeBatch)
	words := strings.NewReplacer("{table}", table, "{now}", "clock_timestamp()",
		"{later}", "clock_timestamp() + $1 * INTERVAL '1 microsecond'",
		"{earlier}", "clock_timestamp() - $1 * INTERVAL '1 microsecond'",
		"{age}", "CAST(EXTRACT(EPOCH FROM clock_timestamp() - created_at) * 1000000 AS BIGINT)",
		"{unsent}", unsent, "{unsentP}", unsentP, "{batch}", batch)
	q := queries{lock: `SELECT pg_try_advisory_xact_lock(hashtext('{table}'))`} // ends with the transaction
	purge := purgePostgresSQL
	if !postgres {
		words = strings.NewReplacer("{table}", table, "{now}", "UTC_TIMESTAMP(6)",
			"{later}", "UTC_TIMESTAMP(6) + INTERVAL ? MICROSECOND",
			"{earlier}", "UTC_TIMESTAMP(6) - INTERVAL ? MICROSECOND",
			"{age}", "TIMESTAMPDIFF(MICROSECOND, created_at, UTC_TIMESTAMP(6))",
			"{unsent}", unsent, "{unsentP}", unsentP, "{batch}", batch,
			"$1", "?", "$2", "?", "$3", "?", "$4", "?", "$5", "?")
		purge = purgeMySQLSQL
		// Locks are server wide: the database name keeps two databases apart. A name
		// has at most 64 characters.
		q.lock = `SELECT GET_LOCK(SHA2(CONCAT(DATABASE(), '.{table}'), 224), 0)`
		q.unlock = `SELECT RELEASE_LOCK(SHA2(CONCAT(DATABASE(), '.{table}'), 224))`
	}
	q.probe, q.insert, q.pick = words.Replace(probeSQL), words.Replace(insertSQL), words.Replace(pickSQL)
	q.remove, q.postpone, q.giveUp = words.Replace(removeSQL), words.Replace(postponeSQL), words.Replace(giveUpSQL)
	q.stats, q.lock, q.unlock = words.Replace(statsSQL), words.Replace(q.lock), words.Replace(q.unlock)
	if keep {
		q.remove, q.purge = words.Replace(markSentSQL), words.Replace(purge)
	}
	return q
}

// row is a message of the table.
type row struct {
	id       int64
	msg      brokers.Message
	attempts int
	age      time.Duration
}

// orderKey is what the order of the messages is kept for, "" for none.
func (r *row) orderKey() string {
	if r.msg.Key == "" {
		return ""
	}
	return r.msg.Topic + "\x00" + r.msg.Key
}

// insertMessage adds msg within tx.
func (q queries) insertMessage(ctx context.Context, tx *sql.Tx, msg *brokers.Message) error {
	headers, err := json.Marshal(msg.Headers)
	if err != nil {
		return fmt.Errorf("encode headers: %w", err)
	}
	payload := msg.Payload
	if payload == nil {
		payload = []byte{} // the column is not nullable
	}
	if _, err := tx.ExecContext(ctx, q.insert, msg.ID, msg.Topic, msg.Key, string(headers), payload); err != nil {
		return fmt.Errorf("insert: %w", err)
	}
	return nil
}

// locked takes the lock of the table within tx, and reports whether it got it.
func (q queries) locked(ctx context.Context, tx *sql.Tx) (bool, error) {
	var ok sql.NullBool
	if err := tx.QueryRowContext(ctx, q.lock).Scan(&ok); err != nil {
		return false, fmt.Errorf("lock: %w", err)
	}
	return ok.Bool, nil
}

// releaseTimeout bounds release, which runs even when ctx has ended.
const releaseTimeout = 3 * time.Second

// release gives back the lock that locked took on conn, where the end of the
// transaction does not.
func (q queries) release(ctx context.Context, conn *sql.Conn) {
	if q.unlock == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), releaseTimeout)
	defer cancel()
	var ok sql.NullBool
	if err := conn.QueryRowContext(ctx, q.unlock).Scan(&ok); err != nil {
		// Close the connection, and the lock with it: in the pool it would keep it.
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
	}
}

// pickMessages returns the next messages to send, oldest first.
func (q queries) pickMessages(ctx context.Context, tx *sql.Tx, limit int) (picked []row, err error) {
	rows, err := tx.QueryContext(ctx, q.pick, limit)
	if err != nil {
		return nil, fmt.Errorf("read: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var (
			r       row
			headers string
			micros  int64
		)
		if err := rows.Scan(&r.id, &r.msg.ID, &r.msg.Topic, &r.msg.Key, &headers, &r.msg.Payload, &r.attempts, &micros); err != nil {
			return nil, fmt.Errorf("read: %w", err)
		}
		if err := json.Unmarshal([]byte(headers), &r.msg.Headers); err != nil {
			return nil, fmt.Errorf("headers of message %s: %w", r.msg.ID, err)
		}
		r.age = time.Duration(micros) * time.Microsecond
		picked = append(picked, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read: %w", err)
	}
	return picked, nil
}

func cut(s string) string {
	s = strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", ""), "")
	if utf8.RuneCountInString(s) > maxError {
		s = string([]rune(s)[:maxError])
	}
	return s
}
