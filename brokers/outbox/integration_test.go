//go:build integration

package outbox

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/brokers"
	"github.com/bachhieu/go-micro-chassis/brokers/nats"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/database/sqldb"
)

// Integration tests run against real servers: make dev-up, then
// make test-integration. A database whose DSN variable is empty is skipped. They
// replace the default manager of sqldb: none is parallel.

// database is a table of its own in a real database.
type database struct {
	driver string
	db     *sql.DB
	table  string
}

// eachDatabase runs test on PostgreSQL and on MySQL.
func eachDatabase(t *testing.T, test func(t *testing.T, d *database)) {
	t.Helper()
	for driver, env := range map[string]string{
		sqldb.DriverPostgres: "CHASSIS_TEST_POSTGRES_DSN",
		sqldb.DriverMySQL:    "CHASSIS_TEST_MYSQL_DSN",
	} {
		t.Run(driver, func(t *testing.T) {
			dsn := os.Getenv(env)
			if dsn == "" {
				t.Skipf("%s not set; run make dev-up and make test-integration", env)
			}
			test(t, openDatabase(t, driver, dsn))
		})
	}
}

func openDatabase(t *testing.T, driver, dsn string) *database {
	t.Helper()
	ctx := context.Background()
	client := sqldb.DefaultClientConfig()
	client.Driver, client.DSN = driver, config.Secret(dsn)
	m := sqldb.NewManager(sqldb.WithConfig(sqldb.Config{Clients: map[string]sqldb.ClientConfig{"master": client}}))
	if err := m.Init(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Stop(ctx) })
	t.Cleanup(sqldb.ReplaceDefault(m))
	db, err := m.Client("master")
	if err != nil {
		t.Fatal(err)
	}
	d := &database{driver: driver, db: db, table: "outbox_it_" + brokers.NewID()[:8]}
	schema, err := os.ReadFile("schema/" + driver + ".sql")
	if err != nil {
		t.Fatal(err)
	}
	d.exec(t, strings.NewReplacer("outbox_key", d.table+"_key", "outbox_unsent", d.table+"_unsent",
		"outbox_sent", d.table+"_sent", "TABLE outbox", "TABLE "+d.table, "ON outbox", "ON "+d.table).Replace(string(schema)))
	t.Cleanup(func() { d.exec(t, "DROP TABLE "+d.table) })
	return d
}

func (d *database) exec(t *testing.T, query string) {
	t.Helper()
	if _, err := d.db.ExecContext(context.Background(), query); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

func (d *database) count(t *testing.T, where string) int {
	t.Helper()
	var n int
	if err := d.db.QueryRowContext(context.Background(), "SELECT count(*) FROM "+d.table+" WHERE "+where).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// config returns a config that looks for messages often.
func (d *database) config() Config {
	cfg := validConfig()
	cfg.Table, cfg.PollInterval = d.table, 20*time.Millisecond
	return cfg
}

// start runs an outbox on the table.
func (d *database) start(t *testing.T, p brokers.Publisher, cfg Config) *Outbox {
	t.Helper()
	ctx := context.Background()
	o := New("it", p, WithConfig(cfg))
	if err := o.Init(ctx); err != nil {
		t.Fatal(err)
	}
	ready, result := make(chan struct{}), make(chan error, 1)
	go func() { result <- o.Start(ctx, func() { close(ready) }) }()
	<-ready
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if err := errors.Join(o.Stop(ctx), <-result); err != nil {
			t.Errorf("stop: %v", err)
		}
	})
	return o
}

// add adds messages in one transaction.
func (d *database) add(t *testing.T, o *Outbox, msgs ...*brokers.Message) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, m := range msgs {
		if err := o.Add(ctx, tx, m); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func message(key, payload string) *brokers.Message {
	return &brokers.Message{Topic: "orders.created", Key: key, Payload: []byte(payload)}
}

// broker is a publisher in memory. Payloads in bad fail.
type broker struct {
	mu   sync.Mutex
	bad  map[string]bool
	msgs []*brokers.Message
	ctxs []context.Context //nolint:containedctx // what Publish got

	blockOn string        // Publish waits for its context on this payload
	blocked chan struct{} // closed when it does
}

func (b *broker) Publish(ctx context.Context, msg *brokers.Message) error {
	payload := string(msg.Payload)
	b.mu.Lock()
	if b.blockOn != "" && payload == b.blockOn {
		b.blockOn = ""
		close(b.blocked)
		b.mu.Unlock()
		<-ctx.Done()
		return ctx.Err()
	}
	defer b.mu.Unlock()
	if b.bad[payload] {
		return errors.New("message refused")
	}
	b.msgs = append(b.msgs, msg)
	b.ctxs = append(b.ctxs, ctx)
	return nil
}

func (b *broker) fix() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.bad = nil
}

func (b *broker) payloads() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var got []string
	for _, m := range b.msgs {
		got = append(got, string(m.Payload))
	}
	return got
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timeout: %s", what)
		}
	}
}

func TestIntegrationSendsWhatIsCommitted(t *testing.T) {
	prev := otel.GetTextMapPropagator()
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() { otel.SetTextMapPropagator(prev) })
	eachDatabase(t, func(t *testing.T, d *database) {
		b := &broker{}
		o := d.start(t, b, d.config())

		sc := trace.NewSpanContext(trace.SpanContextConfig{TraceID: trace.TraceID{7}, SpanID: trace.SpanID{8}, TraceFlags: trace.FlagsSampled})
		ctx := trace.ContextWithSpanContext(context.Background(), sc)
		tx, err := d.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := o.Add(ctx, tx, message("1", "rolled back")); err != nil {
			t.Fatal(err)
		}
		if err := tx.Rollback(); err != nil {
			t.Fatal(err)
		}
		if tx, err = d.db.BeginTx(ctx, nil); err != nil {
			t.Fatal(err)
		}
		sent := &brokers.Message{Topic: "orders.created", Key: "khóa", Payload: []byte{0, 1, 0xff}, Headers: map[string]string{"kind": "đơn"}}
		if err := o.Add(ctx, tx, sent); err != nil {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
		if got := b.payloads(); len(got) != 0 {
			t.Fatalf("%q sent before the commit", got)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "the table is empty", func() bool { return d.count(t, "1 = 1") == 0 })
		d.add(t, o, &brokers.Message{Topic: "empty"})
		waitFor(t, "two messages", func() bool { return len(b.payloads()) == 2 })

		got := b.msgs[0]
		if got.ID == "" || got.ID != sent.ID || got.Topic != sent.Topic || got.Key != sent.Key ||
			!slices.Equal(got.Payload, sent.Payload) || !maps.Equal(got.Headers, sent.Headers) {
			t.Errorf("sent %+v, want %+v", got, sent)
		}
		if got := trace.SpanContextFromContext(b.ctxs[0]); got.TraceID() != sc.TraceID() || !got.IsSampled() {
			t.Errorf("trace of the message = %v, want the one of Add", got)
		}
		if got := trace.SpanContextFromContext(b.ctxs[1]); got.IsValid() {
			t.Errorf("a message without a trace got %v", got)
		}
	})
}

func TestIntegrationBadMessageDoesNotBlockOthers(t *testing.T) {
	eachDatabase(t, func(t *testing.T, d *database) {
		b := &broker{bad: map[string]bool{"a1": true}}
		o := d.start(t, b, d.config())
		d.add(t, o, message("a", "a1"), message("a", "a2"), message("b", "b1"), message("", "c1"))
		waitFor(t, "b1 and c1", func() bool { return slices.Equal(b.payloads(), []string{"b1", "c1"}) })
		d.add(t, o, message("a", "a3"), message("b", "b2"))
		waitFor(t, "b2", func() bool { return slices.Contains(b.payloads(), "b2") })
		if n := d.count(t, "attempts >= 1 AND last_error = 'message refused' AND failed_at IS NULL"); n != 1 {
			t.Errorf("%d messages are marked as tried, want 1", n)
		}
		b.fix()
		waitFor(t, "the table is empty", func() bool { return d.count(t, "1 = 1") == 0 })
		if got, want := b.payloads(), []string{"b1", "c1", "b2", "a1", "a2", "a3"}; !slices.Equal(got, want) {
			t.Errorf("sent %q, want %q", got, want)
		}
	})
}

func TestIntegrationSetsOldMessageAside(t *testing.T) {
	m := chassistest.NewMetrics(t)
	prev := otel.GetMeterProvider()
	otel.SetMeterProvider(m.Provider)
	t.Cleanup(func() { otel.SetMeterProvider(prev) })
	eachDatabase(t, func(t *testing.T, d *database) {
		b := &broker{bad: map[string]bool{"a1": true}}
		cfg := d.config()
		cfg.GiveUpAfter = time.Millisecond
		o := d.start(t, b, cfg)
		time.Sleep(50 * time.Millisecond)
		d.add(t, o, message("a", "a1"), message("a", "a2"))
		time.Sleep(5 * time.Millisecond)
		waitFor(t, "a2", func() bool { return slices.Equal(b.payloads(), []string{"a2"}) })
		waitFor(t, "a2 is deleted", func() bool { return d.count(t, "failed_at IS NULL") == 0 })
		if n := d.count(t, "failed_at IS NOT NULL AND last_error = 'message refused'"); n != 1 {
			t.Errorf("%d messages set aside, want 1", n)
		}
		if err := o.count(context.Background()); err != nil {
			t.Fatal(err)
		}
		name := attribute.String("outbox", "it")
		if v, ok := m.Value(t, "chassis.outbox.failed", name); !ok || v != 1 {
			t.Errorf("failed = %v, %v; want 1", v, ok)
		}
		if v, ok := m.Value(t, "chassis.outbox.pending", name); !ok || v != 0 {
			t.Errorf("pending = %v, %v; want 0", v, ok)
		}
		if v, _ := m.Value(t, "chassis.outbox.messages", name, attribute.String("result", resultGivenUp)); v < 1 {
			t.Errorf("given up = %v, want at least 1", v)
		}
	})
}

func TestIntegrationReplicasSendOnceAndInOrder(t *testing.T) {
	eachDatabase(t, func(t *testing.T, d *database) {
		const messages = 300
		b := &broker{}
		cfg := d.config()
		cfg.PollInterval, cfg.BatchSize = time.Millisecond, 7
		var o *Outbox
		for range 3 {
			o = d.start(t, b, cfg)
		}
		var want []string
		for i := range messages {
			want = append(want, fmt.Sprint(i))
			d.add(t, o, message("a", want[i]))
		}
		waitFor(t, "the table is empty", func() bool { return d.count(t, "1 = 1") == 0 })
		if got := b.payloads(); !slices.Equal(got, want) {
			t.Errorf("sent %d messages %q, want %d in order", len(got), got, messages)
		}
	})
}

// TestIntegrationSlowBrokerAndCrash checks that Add does not wait for a message
// that is being sent, and that a message whose deletion was lost is sent again.
func TestIntegrationSlowBrokerAndCrash(t *testing.T) {
	eachDatabase(t, func(t *testing.T, d *database) {
		ctx := context.Background()
		b := &broker{blockOn: "2", blocked: make(chan struct{})}
		o := d.start(t, b, d.config())
		d.add(t, o, message("a", "1"), message("a", "2"))
		<-b.blocked
		d.add(t, o, message("a", "3")) // fails after 3s if it has to wait

		short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		defer cancel()
		if err := o.Stop(short); err != nil {
			t.Fatal(err)
		}
		if n := d.count(t, "attempts = 0"); n != 3 {
			t.Fatalf("%d messages left, want 3", n)
		}
		d.start(t, b, d.config())
		waitFor(t, "the table is empty", func() bool { return d.count(t, "1 = 1") == 0 })
		if got, want := b.payloads(), []string{"1", "1", "2", "3"}; !slices.Equal(got, want) {
			t.Fatalf("sent %q, want %q", got, want)
		}
		if b.msgs[0].ID != b.msgs[1].ID {
			t.Errorf("IDs %s and %s, want the same", b.msgs[0].ID, b.msgs[1].ID)
		}
	})
}

func TestIntegrationMissingTable(t *testing.T) {
	eachDatabase(t, func(t *testing.T, d *database) {
		cfg := d.config()
		cfg.Table += "_missing"
		if err := New("it", &broker{}, WithConfig(cfg)).Init(context.Background()); err == nil || !strings.Contains(err.Error(), "is the migration missing?") {
			t.Errorf("Init = %v, want a hint about the migration", err)
		}
	})
}

func TestIntegrationKeepsSentMessages(t *testing.T) {
	eachDatabase(t, func(t *testing.T, d *database) {
		cfg := d.config()
		cfg.Keep = time.Hour
		b := &broker{}
		o := d.start(t, b, cfg)
		d.add(t, o, message("1", "a"), message("1", "b"))
		waitFor(t, "two messages", func() bool { return len(b.payloads()) == 2 })
		waitFor(t, "both marked sent", func() bool { return d.count(t, "sent_at IS NOT NULL") == 2 })
		time.Sleep(100 * time.Millisecond)
		if got := b.payloads(); len(got) != 2 {
			t.Fatalf("sent %q, want a kept message sent once", got)
		}

		// Older than keep: the next outbox deletes them in its first round.
		older := "sent_at - INTERVAL '2 hours'"
		if d.driver == sqldb.DriverMySQL {
			older = "sent_at - INTERVAL 2 HOUR"
		}
		d.add(t, o, message("2", "c"))
		waitFor(t, "three messages", func() bool { return len(b.payloads()) == 3 })
		waitFor(t, "the third marked sent", func() bool { return d.count(t, "sent_at IS NOT NULL") == 3 })
		d.exec(t, "UPDATE "+d.table+" SET sent_at = "+older+" WHERE message_key = '1'")
		d.start(t, b, cfg)
		waitFor(t, "the old ones deleted", func() bool { return d.count(t, "1 = 1") == 1 })
		if d.count(t, "message_key = '2'") != 1 {
			t.Error("a message kept for less than keep was deleted")
		}
	})
}

func TestIntegrationKeepNeedsSentAt(t *testing.T) {
	eachDatabase(t, func(t *testing.T, d *database) {
		d.exec(t, "ALTER TABLE "+d.table+" DROP COLUMN sent_at")
		cfg := d.config()
		if err := New("it", &broker{}, WithConfig(cfg)).Init(context.Background()); err != nil {
			t.Errorf("Init without keep = %v, want nil: sent_at is only for keep", err)
		}
		cfg.Keep = time.Hour
		if err := New("it", &broker{}, WithConfig(cfg)).Init(context.Background()); err == nil || !strings.Contains(err.Error(), "sent_at") {
			t.Errorf("Init with keep = %v, want a hint about sent_at", err)
		}
	})
}

func TestIntegrationModuleContract(t *testing.T) {
	eachDatabase(t, func(t *testing.T, d *database) {
		chassistest.RunModuleContract(t, func(testing.TB) app.Module { return New("it", &broker{}, WithConfig(d.config())) })
	})
}

// TestIntegrationNATS sends through a real broker.
func TestIntegrationNATS(t *testing.T) {
	url := os.Getenv("CHASSIS_TEST_NATS_URL")
	if url == "" {
		t.Skip("CHASSIS_TEST_NATS_URL not set; run make dev-up and make test-integration")
	}
	eachDatabase(t, func(t *testing.T, d *database) {
		ctx := context.Background()
		subject := "chassis-it-" + brokers.NewID()[:8]
		in := &broker{}
		cfg := nats.DefaultConfig()
		cfg.URLs, cfg.JetStream, cfg.Group = []string{url}, false, subject
		client := nats.New("it", nats.WithConfig(cfg), nats.WithSubscription(subject, in.Publish))
		if err := client.Init(ctx); err != nil {
			t.Fatal(err)
		}
		ready, result := make(chan struct{}), make(chan error, 1)
		go func() { result <- client.Start(ctx, func() { close(ready) }) }()
		<-ready
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			if err := errors.Join(client.Stop(ctx), <-result); err != nil {
				t.Errorf("stop: %v", err)
			}
		})
		o := d.start(t, client, d.config())
		msg := &brokers.Message{Topic: subject, Key: "1", Payload: []byte("paid")}
		d.add(t, o, msg)
		waitFor(t, "the message arrives", func() bool { return len(in.payloads()) == 1 })
		if got := in.msgs[0]; got.ID != msg.ID || string(got.Payload) != "paid" {
			t.Errorf("got %+v, want ID %s", got, msg.ID)
		}
	})
}
