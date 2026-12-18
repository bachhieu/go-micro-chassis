// Package outbox sends a message if, and only if, a database transaction
// commits. Without it, a process that dies between the two leaves an order
// without its message, or a message without its order.
//
//	events := kafka.New("events")
//	box := outbox.New("orders", events) // section outbox.orders
//	_ = a.Register(db, events, box)     // after what it uses
//
//	tx, err := db.BeginTx(ctx, nil)
//	// ... insert the order with tx ...
//	err = box.Add(ctx, tx, &brokers.Message{Topic: "orders.created", Key: id, Payload: body})
//	// ... commit tx ...
//
// Add writes the message into a table of the same database. The module reads the
// table, sends the messages and deletes them. With keep, it sets sent_at instead
// and deletes them once they are older than keep, to look into a problem. One
// replica sends at a time, the one that holds a lock of the database.
//
// The table comes from a migration of the service: copy schema/postgres.sql or
// schema/mysql.sql.
//
// # Delivery
//
// A message is sent at least once: after a crash it may be sent again, with the
// same Message.ID. A message that cannot be sent is tried again, after 1s at first
// and then up to every minute, while the others go on. Messages with the same Topic
// and Key stay in order: they wait for it. After give_up_after it is set aside,
// which is logged at error: it stays in the table with failed_at and last_error. To
// send it after all:
//
//	UPDATE outbox SET failed_at = NULL, created_at = now() WHERE id = ...
//
// with UTC_TIMESTAMP(6) for now() on MySQL.
//
// See docs/adr/0014-outbox.md.
package outbox

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/brokers"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/database/sqldb"
	"github.com/bachhieu/go-micro-chassis/logger"
)

const (
	// maxWait caps the wait before a message is tried again.
	maxWait = time.Minute
	// maxFailures in a row mean that the broker is down, not the messages bad.
	maxFailures = 5
	// statsInterval is how often the messages that wait are counted.
	statsInterval = 15 * time.Second
	// purgeInterval is how often the sent messages that are kept no longer are
	// deleted, when they are kept.
	purgeInterval = time.Minute
)

// ErrNotReady is returned by Add before Init.
var ErrNotReady = errors.New("outbox: not ready")

// Outbox is a table of messages to send. It implements app.Module.
type Outbox struct {
	name      string
	publisher brokers.Publisher
	cfg       Config
	cfgSet    bool

	mu      sync.RWMutex
	db      *sql.DB // guarded by mu, as is queries; nil before Init
	queries queries

	stop     chan struct{}
	stopOnce sync.Once
	done     chan struct{} // closed when the sending has ended
	cancel   context.CancelFunc
	started  bool

	metrics *metrics
	failing bool      // the last round failed, and was logged
	counted time.Time // when the waiting messages were counted
	purged  time.Time // when the sent messages were last deleted
}

var _ app.Module = (*Outbox)(nil)

// Option configures an Outbox.
type Option func(*Outbox)

// WithConfig sets the config, best made from DefaultConfig, and skips the config
// section.
func WithConfig(c Config) Option {
	return func(o *Outbox) { o.cfg, o.cfgSet = c, true }
}

// New returns the outbox whose config section is outbox.<name>. It sends with
// publisher, such as a client of brokers/kafka.
func New(name string, publisher brokers.Publisher, opts ...Option) *Outbox {
	o := &Outbox{name: name, publisher: publisher, cfg: DefaultConfig(), stop: make(chan struct{}), done: make(chan struct{})}
	for _, opt := range opts {
		opt(o)
	}
	return o
}

// Name returns the name of the outbox.
func (o *Outbox) Name() string { return Section + "." + o.name }

// Category returns "brokers".
func (*Outbox) Category() string { return "brokers" }

// Validate does nothing: Init reads and validates the config.
func (*Outbox) Validate(context.Context) error { return nil }

// Check returns nil: the broker and the database have their own checks.
func (*Outbox) Check(context.Context) error { return nil }

// Init reads the config section, unless WithConfig was given, and looks for the
// table.
func (o *Outbox) Init(ctx context.Context) error {
	if o.publisher == nil {
		return fmt.Errorf("outbox %s: nil publisher", o.name)
	}
	if !o.cfgSet {
		if err := config.UnmarshalKey(o.Name(), &o.cfg); err != nil {
			return fmt.Errorf("outbox %s: %w", o.name, err)
		}
	}
	if err := o.cfg.Validate(); err != nil {
		return fmt.Errorf("outbox %s: %w", o.name, err)
	}
	db, err := sqldb.GetClient(o.cfg.SQLClient)
	if err != nil {
		return fmt.Errorf("outbox %s: %w", o.name, err)
	}
	var version string
	if err := db.QueryRowContext(ctx, "SELECT version()").Scan(&version); err != nil {
		return fmt.Errorf("outbox %s: ask the version of the database: %w", o.name, err)
	}
	q := newQueries(version, o.cfg.Table, o.cfg.Keep > 0)
	var n int
	if err := db.QueryRowContext(ctx, q.probe).Scan(&n); err != nil {
		if o.cfg.Keep > 0 {
			return fmt.Errorf("outbox %s: read table %s, is the migration or the column sent_at (for keep) missing? %w",
				o.name, o.cfg.Table, err)
		}
		return fmt.Errorf("outbox %s: read table %s, is the migration missing? %w", o.name, o.cfg.Table, err)
	}
	if o.metrics, err = newMetrics(o.name); err != nil {
		return fmt.Errorf("outbox %s: %w", o.name, err)
	}
	o.mu.Lock()
	o.db, o.queries = db, q
	o.mu.Unlock()
	return nil
}

// Add makes msg be sent once tx commits. It sets msg.ID if it is empty, and adds
// the trace headers.
func (o *Outbox) Add(ctx context.Context, tx *sql.Tx, msg *brokers.Message) error {
	o.mu.RLock()
	q, ready := o.queries, o.db != nil
	o.mu.RUnlock()
	switch {
	case !ready:
		return fmt.Errorf("%w: %s", ErrNotReady, o.name)
	case msg.Topic == "":
		return fmt.Errorf("outbox %s: empty topic", o.name)
	}
	if msg.ID == "" {
		msg.ID = brokers.NewID()
	}
	if msg.Headers == nil {
		msg.Headers = map[string]string{}
	}
	otel.GetTextMapPropagator().Inject(ctx, propagation.MapCarrier(msg.Headers))
	if err := q.insertMessage(ctx, tx, msg); err != nil {
		return fmt.Errorf("outbox %s: add to %s: %w", o.name, msg.Topic, err)
	}
	return nil
}

// Start sends the messages until Stop, or until ctx ends.
func (o *Outbox) Start(ctx context.Context, ready func()) error {
	base, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	o.mu.Lock()
	o.cancel, o.started = cancel, true
	o.mu.Unlock()
	go func() {
		defer close(o.done)
		o.run(base)
	}()
	ready()
	select {
	case <-o.done:
		return nil
	case <-ctx.Done():
		o.stopOnce.Do(func() { close(o.stop) })
		cancel()
		<-o.done
		return fmt.Errorf("outbox %s: %w", o.name, ctx.Err())
	}
}

// Stop waits for the message that is being sent; the others stay in the table for
// another replica, or the next start.
func (o *Outbox) Stop(ctx context.Context) error {
	o.stopOnce.Do(func() { close(o.stop) })
	o.mu.RLock()
	started, cancel := o.started, o.cancel
	o.mu.RUnlock()
	if started {
		select {
		case <-o.done:
		case <-ctx.Done():
			cancel()
			<-o.done
		}
	}
	if o.metrics != nil {
		o.metrics.unregister()
	}
	return nil
}

// untraced returns the context for the queries of a round: their parent span is
// one that is not sampled, or they would be many traces about nothing.
func untraced(ctx context.Context) context.Context {
	return trace.ContextWithSpanContext(ctx, trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: trace.TraceID{1}, SpanID: trace.SpanID{1},
	}))
}

func (o *Outbox) stopped() bool {
	select {
	case <-o.stop:
		return true
	default:
		return false
	}
}

// run sends batch after batch, and waits when there is nothing to send.
func (o *Outbox) run(ctx context.Context) {
	for !o.stopped() {
		more, err := o.round(ctx)
		if time.Since(o.counted) >= statsInterval {
			o.counted = time.Now()
			err = errors.Join(err, o.count(ctx))
		}
		switch {
		case err == nil:
			o.failing = false
		case !o.failing && ctx.Err() == nil:
			o.failing = true
			logger.Error(ctx, "outbox cannot send", "module", o.Name(), "err", err)
		}
		if more && err == nil {
			continue
		}
		t := time.NewTimer(o.cfg.PollInterval)
		select {
		case <-o.stop:
			t.Stop()
		case <-t.C:
		}
	}
}

// round sends one batch, if no other replica is sending. more means that the
// batch was full.
func (o *Outbox) round(ctx context.Context) (more bool, err error) {
	dbCtx := untraced(ctx)
	conn, err := o.db.Conn(dbCtx)
	if err != nil {
		return false, fmt.Errorf("connect: %w", err)
	}
	defer func() { _ = conn.Close() }()
	// Only committed messages, and on MySQL no locks on the gaps between them.
	tx, err := conn.BeginTx(dbCtx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return false, fmt.Errorf("begin: %w", err)
	}
	locked := false
	defer func() {
		_ = tx.Rollback() // does nothing after Commit
		if locked {
			o.queries.release(dbCtx, conn)
		}
	}()
	if locked, err = o.queries.locked(dbCtx, tx); !locked || err != nil {
		return false, err
	}

	batch, err := o.queries.pickMessages(dbCtx, tx, o.cfg.BatchSize)
	if err != nil {
		return false, err
	}
	// What was sent must be deleted even if the rest fails.
	sendErr := o.sendAll(ctx, tx, batch)
	if o.queries.purge != "" && time.Since(o.purged) >= purgeInterval {
		o.purged = time.Now()
		sendErr = errors.Join(sendErr, o.purge(dbCtx, tx))
	}
	if err := tx.Commit(); err != nil {
		return false, errors.Join(sendErr, fmt.Errorf("commit: %w", err))
	}
	return len(batch) == o.cfg.BatchSize, sendErr
}

// purge deletes the sent messages older than keep, a batch at a time.
func (o *Outbox) purge(ctx context.Context, tx *sql.Tx) error {
	for {
		res, err := tx.ExecContext(ctx, o.queries.purge, o.cfg.Keep.Microseconds())
		if err != nil {
			return fmt.Errorf("delete sent messages: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("delete sent messages: %w", err)
		}
		if n < purgeBatch || o.stopped() {
			return nil
		}
	}
}

// errBrokerDown ends a batch after maxFailures.
var errBrokerDown = errors.New("the broker takes no message")

// sendAll sends the messages of batch in order, until Stop. Its error means that
// the rest of the batch waits for the next round.
func (o *Outbox) sendAll(ctx context.Context, tx *sql.Tx, batch []row) error {
	failures := 0
	waiting := map[string]bool{} // order keys with a message that failed
	for i := range batch {
		r := &batch[i]
		key := r.orderKey()
		if o.stopped() {
			return nil
		}
		if key != "" && waiting[key] {
			continue
		}
		err := o.send(ctx, r)
		if err == nil {
			failures = 0
			if _, err := tx.ExecContext(untraced(ctx), o.queries.remove, r.id); err != nil {
				return fmt.Errorf("delete or mark sent: %w", err)
			}
			continue
		}
		if ctx.Err() != nil {
			return err
		}
		waiting[key] = true
		if err := o.postpone(ctx, tx, r, err); err != nil {
			return err
		}
		if failures++; failures == maxFailures {
			return fmt.Errorf("%w: %w", errBrokerDown, err)
		}
	}
	return nil
}

// send publishes one message, as a part of the trace it was added in.
func (o *Outbox) send(ctx context.Context, r *row) error {
	ctx, cancel := context.WithTimeout(ctx, o.cfg.PublishTimeout)
	defer cancel()
	ctx = otel.GetTextMapPropagator().Extract(ctx, propagation.MapCarrier(r.msg.Headers))
	msg := r.msg // Publish may change it
	if err := o.publisher.Publish(ctx, &msg); err != nil {
		o.metrics.count(ctx, resultError)
		return err //nolint:wrapcheck // it names the broker and the topic
	}
	o.metrics.count(ctx, resultSent)
	return nil
}

// postpone makes r wait, or sets it aside when it is too old.
func (o *Outbox) postpone(ctx context.Context, tx *sql.Tx, r *row, cause error) error {
	if r.age >= o.cfg.GiveUpAfter {
		if _, err := tx.ExecContext(untraced(ctx), o.queries.giveUp, cut(cause.Error()), r.id); err != nil {
			return fmt.Errorf("set aside: %w", err)
		}
		o.metrics.count(ctx, resultGivenUp)
		logger.Error(ctx, "outbox message set aside", "module", o.Name(), "id", r.id, "message_id", r.msg.ID,
			"topic", r.msg.Topic, "attempts", r.attempts+1, "err", cause)
		return nil
	}
	if _, err := tx.ExecContext(untraced(ctx), o.queries.postpone, wait(r.attempts).Microseconds(), cut(cause.Error()), r.id); err != nil {
		return fmt.Errorf("postpone: %w", err)
	}
	if r.attempts == 0 && !o.failing { // one log, not one per message, when the broker is down
		logger.Warn(ctx, "outbox message not sent, it is tried again", "module", o.Name(), "message_id", r.msg.ID,
			"topic", r.msg.Topic, "err", cause)
	}
	return nil
}

// wait returns how long a message waits that failed attempts times before: 1s, 2s,
// 4s, ... up to maxWait.
func wait(attempts int) time.Duration {
	if attempts > 5 {
		return maxWait
	}
	return min(time.Second<<attempts, maxWait)
}

// count counts the messages in the table for the metrics. Every replica does.
func (o *Outbox) count(ctx context.Context) error {
	var pending, failed, micros int64
	if err := o.db.QueryRowContext(untraced(ctx), o.queries.stats).Scan(&pending, &failed, &micros); err != nil {
		o.metrics.forget()
		return fmt.Errorf("count: %w", err)
	}
	o.metrics.set(pending, failed, time.Duration(micros)*time.Microsecond)
	return nil
}
