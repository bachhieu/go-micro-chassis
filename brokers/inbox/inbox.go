// Package inbox handles a message once, also when the broker delivers it more
// than once: brokers deliver at least once, and so does brokers/outbox. The inbox
// remembers the Message.ID of each message it handled, in a table of the
// database of the service, in the same transaction as what the handler changes.
// A copy that arrives later finds it there and is skipped.
//
// The simple way: the inbox opens the transaction.
//
//	box := inbox.New("orders") // section inbox.orders
//	events := nats.New("events", nats.WithSubscription("orders.created",
//		box.Handler(func(ctx context.Context, tx *sql.Tx, msg *brokers.Message) error {
//			// ... change the database with tx ...
//		})))
//	_ = a.Register(db, box, events) // the inbox before the consumer
//
// When the handler needs its own transaction, such as one that sets a tenant
// first, it claims the message in it:
//
//	first, err := box.Claim(ctx, tx, msg)
//	if err != nil || !first {
//		return err // a copy: nothing to do
//	}
//	// ... change the database with tx, then commit ...
//
// A message is remembered only if the transaction commits: one whose handler
// fails is handled again when the broker delivers it again. Two replicas that get
// the same message at once handle it once: the second waits for the first.
//
// The module forgets the messages older than keep, every purge_interval. A copy
// that arrives later is handled again. The table comes from a migration of the
// service: copy schema/postgres.sql or schema/mysql.sql.
//
// See docs/adr/0015-inbox.md.
package inbox

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/brokers"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/database/sqldb"
	"github.com/bachhieu/go-micro-chassis/logger"
	"github.com/bachhieu/go-micro-chassis/resilience/retry"
)

// ErrNotReady is returned by Claim before Init.
var ErrNotReady = errors.New("inbox: not ready")

// ErrNoID is the error of a message without an ID: the inbox cannot know whether
// it was handled. It is permanent: retrying does not give it an ID.
var ErrNoID = errors.New("inbox: message without an ID")

// Func handles a message within tx, which the inbox commits if it returns nil.
type Func func(ctx context.Context, tx *sql.Tx, msg *brokers.Message) error

// Inbox remembers the messages that were handled. It implements app.Module.
type Inbox struct {
	name   string
	cfg    Config
	cfgSet bool

	mu      sync.RWMutex
	db      *sql.DB // guarded by mu, as is queries; nil before Init
	queries queries
	metrics *metrics

	stop     chan struct{}
	stopOnce sync.Once
	done     chan struct{} // closed when the purging has ended
	started  bool
}

var _ app.Module = (*Inbox)(nil)

// New returns the inbox whose config section is inbox.<name>. The name is also
// what its rows carry in the table.
func New(name string, opts ...Option) *Inbox {
	i := &Inbox{name: name, cfg: DefaultConfig(), stop: make(chan struct{}), done: make(chan struct{})}
	for _, opt := range opts {
		opt(i)
	}
	return i
}

// Name returns the name of the inbox.
func (i *Inbox) Name() string { return Section + "." + i.name }

// Category returns "brokers".
func (*Inbox) Category() string { return "brokers" }

// Validate does nothing: Init reads and validates the config.
func (*Inbox) Validate(context.Context) error { return nil }

// Check returns nil: the database has its own check.
func (*Inbox) Check(context.Context) error { return nil }

// Init reads the config section, unless WithConfig was given, and looks for the
// table.
func (i *Inbox) Init(ctx context.Context) error {
	if !i.cfgSet {
		if err := config.UnmarshalKey(i.Name(), &i.cfg); err != nil {
			return fmt.Errorf("inbox %s: %w", i.name, err)
		}
	}
	if err := i.cfg.Validate(); err != nil {
		return fmt.Errorf("inbox %s: %w", i.name, err)
	}
	db, err := sqldb.GetClient(i.cfg.SQLClient)
	if err != nil {
		return fmt.Errorf("inbox %s: %w", i.name, err)
	}
	var version string
	if err := db.QueryRowContext(ctx, "SELECT version()").Scan(&version); err != nil {
		return fmt.Errorf("inbox %s: ask the version of the database: %w", i.name, err)
	}
	q := newQueries(version, i.cfg.Table)
	var n int
	if err := db.QueryRowContext(ctx, q.probe).Scan(&n); err != nil {
		return fmt.Errorf("inbox %s: read table %s, is the migration missing? %w", i.name, i.cfg.Table, err)
	}
	m, err := newMetrics(i.name)
	if err != nil {
		return fmt.Errorf("inbox %s: %w", i.name, err)
	}
	i.mu.Lock()
	i.db, i.queries, i.metrics = db, q, m
	i.mu.Unlock()
	return nil
}

// Claim records msg within tx, and reports whether it is the first time: false
// means that a committed transaction already claimed it, and the caller skips
// it. The record counts only if tx commits. Claim waits for another transaction
// that claimed msg and has not ended. tx belongs to the database of the inbox.
func (i *Inbox) Claim(ctx context.Context, tx *sql.Tx, msg *brokers.Message) (bool, error) {
	i.mu.RLock()
	q, m, ready := i.queries, i.metrics, i.db != nil
	i.mu.RUnlock()
	switch {
	case !ready:
		return false, fmt.Errorf("%w: %s", ErrNotReady, i.name)
	case msg.ID == "":
		return false, retry.Permanent(fmt.Errorf("inbox %s: topic %s: %w", i.name, msg.Topic, ErrNoID))
	}
	first, err := q.claim(ctx, tx, i.name, msg.ID)
	if err != nil {
		return false, fmt.Errorf("inbox %s: claim %s: %w", i.name, msg.ID, err)
	}
	if !first {
		m.count(ctx, resultDuplicate)
		logger.Info(ctx, "inbox message already handled", "module", i.Name(), "message_id", msg.ID, "topic", msg.Topic)
		return false, nil
	}
	m.count(ctx, resultNew)
	return true, nil
}

// Handler returns a brokers.Handler that calls fn once per message: in a
// transaction of the database of the inbox, after Claim. A copy of a message that
// was handled is acknowledged without calling fn. An error of fn rolls back the
// transaction, and the broker delivers the message again.
func (i *Inbox) Handler(fn Func) brokers.Handler {
	return func(ctx context.Context, msg *brokers.Message) error {
		i.mu.RLock()
		db := i.db
		i.mu.RUnlock()
		if db == nil {
			return fmt.Errorf("%w: %s", ErrNotReady, i.name)
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("inbox %s: begin: %w", i.name, err)
		}
		defer func() { _ = tx.Rollback() }() // does nothing after Commit
		first, err := i.Claim(ctx, tx, msg)
		if err != nil || !first {
			return err
		}
		if err := fn(ctx, tx, msg); err != nil {
			return err //nolint:wrapcheck // the error of the handler, which may be permanent
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("inbox %s: commit %s: %w", i.name, msg.ID, err)
		}
		return nil
	}
}

// Start forgets the old messages until Stop, or until ctx ends.
func (i *Inbox) Start(ctx context.Context, ready func()) error {
	base, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	i.mu.Lock()
	i.started = true
	i.mu.Unlock()
	go func() {
		defer close(i.done)
		i.run(base)
	}()
	ready()
	select {
	case <-i.done:
		return nil
	case <-ctx.Done():
		i.stopOnce.Do(func() { close(i.stop) })
		cancel()
		<-i.done
		return fmt.Errorf("inbox %s: %w", i.name, ctx.Err())
	}
}

// Stop ends the purging; a delete under way ends with ctx.
func (i *Inbox) Stop(ctx context.Context) error {
	i.stopOnce.Do(func() { close(i.stop) })
	i.mu.RLock()
	started := i.started
	i.mu.RUnlock()
	if started {
		select {
		case <-i.done:
		case <-ctx.Done():
			return fmt.Errorf("inbox %s: %w", i.name, ctx.Err())
		}
	}
	return nil
}

func (i *Inbox) stopped() bool {
	select {
	case <-i.stop:
		return true
	default:
		return false
	}
}

// run forgets the old messages at once, then every purge_interval.
func (i *Inbox) run(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { // a delete under way ends with Stop
		select {
		case <-i.stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	failing := false
	for !i.stopped() {
		switch err := i.purge(ctx); {
		case err == nil:
			failing = false
		case !failing && ctx.Err() == nil:
			failing = true // once per outage
			logger.Warn(ctx, "inbox cannot forget old messages, it tries again", "module", i.Name(), "err", err)
		}
		t := time.NewTimer(i.cfg.PurgeInterval)
		select {
		case <-i.stop:
			t.Stop()
		case <-t.C:
		}
	}
}

// purge deletes the rows older than keep, a batch at a time.
func (i *Inbox) purge(ctx context.Context) error {
	ctx = untraced(ctx)
	for !i.stopped() {
		n, err := i.queries.purgeOnce(ctx, i.db, i.name, i.cfg.Keep.Microseconds())
		if err != nil {
			return err
		}
		i.metrics.forget(ctx, n)
		if n < purgeBatch {
			return nil
		}
	}
	return nil
}

// untraced returns the context of the deletes: their parent span is one that is
// not sampled, or they would be many traces about nothing.
func untraced(ctx context.Context) context.Context {
	return trace.ContextWithSpanContext(ctx, trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: trace.TraceID{1}, SpanID: trace.SpanID{1},
	}))
}
