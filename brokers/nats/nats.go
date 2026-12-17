// Package nats is the NATS adapter of the brokers contract: a Client is one
// connection, as an app module, that publishes and runs the handlers of its
// subscriptions.
//
//	n := nats.New("orders",
//		nats.WithSubscription("orders.*.created", handleOrderCreated))
//	_ = a.Register(db, n, httpServer)
//	// in a handler:
//	err := n.Publish(ctx, &brokers.Message{Topic: "orders.42.created", Payload: body})
//
// The section nats.<name> holds the URLs, the credentials, the stream and
// the processing settings; see Config. The client reconnects by itself.
//
// # JetStream
//
// This is the default. Publish returns once a stream has the message; a
// subject that no stream holds is an error. The stream drops a message
// published twice with the same Message.ID within its duplicate window (2
// minutes by default).
//
// Each subscription reads through a durable consumer of Config.Stream, named
// <group>-<subject> with "." as "_", "*" as "any" and ">" as "all". Init
// creates it when it is missing. A message is acknowledged only once its
// handler returned nil, or once it was written to the dead letter subject
// (see the brokers package for retries and dead letters), and is delivered
// again otherwise: at once when its replica stops, after AckWait when it
// crashed. A message delivered more than MaxDeliveries times goes to the
// dead letter subject without running the handler. Messages are not handled
// in order when there are several replicas or Concurrency is above 1.
//
// The dead letter subject must belong to a stream, and must not match a
// subscription.
//
// # Core NATS
//
// With jetstream: false nothing is stored and nothing is acknowledged:
// Publish returns once the server has the message, whether or not anybody
// listens. A handler is retried and its message dead-lettered as usual, but
// a message whose process crashes, or reaches its shutdown deadline, is
// lost. Stop handles the messages already received.
//
// # Backlog
//
// With JetStream, chassis.brokers.consumer.lag is the number of messages not
// delivered yet and .pending that of those not acknowledged yet.
package nats

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/brokers"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger"
)

const (
	system = "nats"
	// flushTimeout bounds sending the last acknowledgements, in Stop.
	flushTimeout = time.Second
)

// ErrNotConnected means the client is not connected to a server.
var ErrNotConnected = errors.New("nats: not connected")

type subscription struct {
	subject string
	handler brokers.Handler
	proc    *brokers.Processor
	disp    *brokers.Dispatcher
	backlog metric.Registration
	lastErr atomic.Pointer[error] // last read error, nil once a read succeeds

	core   *nats.Subscription // core NATS only
	closed chan struct{}      // closed once core got its last message
}

// Client is a NATS connection. It implements app.Module and
// brokers.Publisher.
type Client struct {
	name     string
	cfg      Config
	cfgSet   bool
	subs     []*subscription
	procOpts []brokers.ProcessorOption
	tp       trace.TracerProvider
	prop     propagation.TextMapPropagator

	conn    *nats.Conn // set by Init
	js      jetstream.JetStream
	pending sync.Map // *brokers.Message -> *pendingMsg to acknowledge

	stopCtx     context.Context // cancelled when Stop begins
	stopCancel  context.CancelFunc
	settled     context.Context // cancelled once no message is in flight
	settledDone context.CancelFunc

	mu       sync.Mutex
	started  bool
	readDone chan struct{} // closed when Start has stopped reading
}

var (
	_ app.Module        = (*Client)(nil)
	_ brokers.Publisher = (*Client)(nil)
)

// New returns a client named name; its config section is nats.<name>.
func New(name string, opts ...Option) *Client {
	c := &Client{name: name, cfg: DefaultConfig(), readDone: make(chan struct{})}
	c.stopCtx, c.stopCancel = context.WithCancel(context.Background())
	c.settled, c.settledDone = context.WithCancel(context.Background())
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// Name returns the client name.
func (c *Client) Name() string { return c.name }

// Category returns "brokers".
func (*Client) Category() string { return "brokers" }

// Validate does nothing: Init reads and validates the config.
func (*Client) Validate(context.Context) error { return nil }

// Init reads the config section, unless WithConfig was given, connects to a
// server and checks the stream, or creates it with Declare. It does not read
// yet: messages flow once Start runs.
func (c *Client) Init(ctx context.Context) error {
	cfg := c.cfg
	if !c.cfgSet {
		if err := config.UnmarshalKey(Section+"."+c.name, &cfg); err != nil {
			return fmt.Errorf("nats %s: %w", c.name, err)
		}
	}
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("nats %s: %w", c.name, err)
	}
	c.cfg = cfg
	if err := c.initSubscriptions(); err != nil {
		return fmt.Errorf("nats %s: %w", c.name, err)
	}
	conn, err := c.connect() //nolint:contextcheck // its callbacks outlive Init
	if err != nil {
		return fmt.Errorf("nats %s: connect: %w", c.name, err)
	}
	c.conn = conn
	if cfg.JetStream {
		if err := c.initJetStream(ctx); err != nil {
			c.unregisterBacklogs()
			conn.Close()
			return fmt.Errorf("nats %s: %w", c.name, err)
		}
	}
	logger.Info(ctx, "nats connected", "module", c.name, "jetstream", cfg.JetStream)
	return nil
}

func (c *Client) initSubscriptions() error {
	if c.cfg.JetStream && len(c.subs) > 0 && (c.cfg.Group == "" || c.cfg.Stream == "") {
		return errors.New("stream and group are required with a subscription")
	}
	seen := map[string]bool{}
	for _, s := range c.subs {
		if s.subject == "" || s.handler == nil {
			return errors.New("subscription with an empty subject or a nil handler")
		}
		name := consumerName(c.cfg.Group, s.subject)
		if seen[name] {
			return fmt.Errorf("two subscriptions have the consumer %s", name)
		}
		seen[name] = true
		if c.cfg.DeadLetter != "" && covers(s.subject, c.cfg.DeadLetter) {
			return fmt.Errorf("dead_letter matches the subscription %s: it would be handled again", s.subject)
		}
		proc, err := brokers.NewProcessor(system, c.name, s.handler, c.cfg.ConsumerConfig, c.procOpts...)
		if err != nil {
			return err
		}
		s.proc, s.disp = proc, brokers.NewDispatcher(proc, func(ctx context.Context, msg *brokers.Message, outcome brokers.Outcome, cause error) {
			c.settle(ctx, s, msg, outcome, cause)
		})
	}
	return nil
}

func (c *Client) connect() (*nats.Conn, error) {
	opts := nats.GetDefaultOptions()
	opts.Servers = c.cfg.URLs
	opts.Name = c.name
	opts.Timeout = c.cfg.ConnectTimeout
	opts.MaxReconnect = -1 // forever
	opts.User, opts.Password = c.cfg.Username, c.cfg.Password.Reveal()
	opts.Token = c.cfg.Token.Reveal()
	if c.cfg.CredentialsFile != "" {
		if err := nats.UserCredentials(c.cfg.CredentialsFile)(&opts); err != nil {
			return nil, fmt.Errorf("credentials_file: %w", err)
		}
	}
	opts.DisconnectedErrCB = func(conn *nats.Conn, err error) {
		if !conn.IsClosed() { // not by Close
			logger.Warn(context.Background(), "nats connection lost, reconnecting", "module", c.name, "err", err)
		}
	}
	opts.ReconnectedCB = func(*nats.Conn) {
		logger.Info(context.Background(), "nats reconnected", "module", c.name)
	}
	opts.AsyncErrorCB = func(_ *nats.Conn, _ *nats.Subscription, err error) {
		logger.Warn(context.Background(), "nats client error", "module", c.name, "err", err)
	}
	return opts.Connect() //nolint:wrapcheck // wrapped by Init
}

// Start reads the subscriptions and runs their handlers until Stop.
func (c *Client) Start(ctx context.Context, ready func()) error {
	c.mu.Lock()
	if c.stopCtx.Err() != nil { // stopped before it started
		c.mu.Unlock()
		ready()
		return nil
	}
	c.started = true
	c.mu.Unlock()

	for _, s := range c.subs {
		s.disp.Start(ctx)
	}
	readCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(c.stopCtx, cancel)() //nolint:contextcheck // ends with Stop, not with ctx
	if c.cfg.JetStream && len(c.subs) > 0 {
		return c.runJetStream(ctx, readCtx, ready)
	}

	defer close(c.readDone)
	if err := c.subscribeCore(ctx); err != nil {
		return fmt.Errorf("nats %s: %w", c.name, err)
	}
	ready()
	<-readCtx.Done()
	return nil
}

// subscribeCore subscribes on core NATS. The callback of a subscription
// waits for a free handler; meanwhile the client buffers.
func (c *Client) subscribeCore(ctx context.Context) error {
	if len(c.subs) == 0 {
		return nil
	}
	// Stop drains what was received, so it does not end the callbacks: the
	// dispatcher refuses the rest once it stops.
	handleCtx := context.WithoutCancel(ctx)
	for _, s := range c.subs {
		sub, err := c.conn.QueueSubscribe(s.subject, c.cfg.Group, func(m *nats.Msg) {
			if err := s.disp.Submit(handleCtx, fromMsg(m.Subject, m.Data, m.Header)); err != nil {
				logger.Warn(handleCtx, "message dropped: consumer stopping", "module", c.name, "topic", m.Subject, "err", err)
			}
		})
		if err != nil {
			return fmt.Errorf("subscribe %s: %w", s.subject, err)
		}
		s.core, s.closed = sub, make(chan struct{})
		sub.SetClosedHandler(func(string) { close(s.closed) })
	}
	ctx, cancel := context.WithTimeout(ctx, c.cfg.ConnectTimeout)
	defer cancel()
	if err := c.conn.FlushWithContext(ctx); err != nil { // the server knows the subscriptions
		return fmt.Errorf("subscribe: %w", err)
	}
	logger.Info(ctx, "consumer started", "module", c.name, "group", c.cfg.Group, "subjects", len(c.subs))
	return nil
}

// settle acknowledges msg, after publishing it to the dead letter subject if
// needed, or gives it back to the server (Abandon). Core NATS has nothing to
// acknowledge.
func (c *Client) settle(ctx context.Context, s *subscription, msg *brokers.Message, outcome brokers.Outcome, cause error) {
	v, _ := c.pending.LoadAndDelete(msg)
	m, _ := v.(*pendingMsg) //nolint:errcheck // nil on core NATS
	if outcome == brokers.DeadLetter {
		// Its own deduplication ID: the stream would take the ID of the
		// message itself for a duplicate.
		if err := c.publish(ctx, s.proc.DeadLetterMessage(msg, cause), "dead-letter-"+msg.ID); err != nil {
			logger.Error(ctx, "dead letter publish failed", "module", c.name, "topic", msg.Topic,
				"message_id", msg.ID, "redelivered", m != nil, "err", err)
			if m != nil {
				_ = m.NakWithDelay(retryWait) // else AckWait brings it back
			}
			return
		}
	}
	if m == nil {
		return
	}
	var err error
	if outcome == brokers.Abandon {
		err = m.Nak()
	} else {
		err = m.Ack()
	}
	if err != nil {
		logger.Error(ctx, "nats ack failed: the message is delivered again", "module", c.name,
			"topic", msg.Topic, "message_id", msg.ID, "err", err)
	}
}

// Publish publishes msg to the subject msg.Topic and returns once a stream
// has it, or the server with core NATS. It sets msg.ID, and the "message-id"
// header, if msg.ID was empty.
func (c *Client) Publish(ctx context.Context, msg *brokers.Message) error {
	return c.publish(ctx, msg, "")
}

// publish publishes msg with a deduplication ID, msg.ID when empty.
func (c *Client) publish(ctx context.Context, msg *brokers.Message, dedupeID string) error {
	if msg.Topic == "" {
		return errors.New("nats: publish: empty topic")
	}
	if c.conn == nil || !c.conn.IsConnected() {
		return fmt.Errorf("nats %s: publish to %s: %w", c.name, msg.Topic, ErrNotConnected)
	}
	if msg.ID == "" {
		msg.ID = brokers.NewID()
	}
	if dedupeID == "" {
		dedupeID = msg.ID
	}
	ctx, end := brokers.StartPublish(ctx, system, msg, c.tp, c.prop)
	msg.SetHeader(brokers.HeaderMessageID, msg.ID)
	sendCtx, cancel := context.WithTimeout(ctx, c.cfg.PublishTimeout)
	defer cancel()
	var err error
	if c.cfg.JetStream {
		_, err = c.js.PublishMsg(sendCtx, toMsg(msg), jetstream.WithMsgID(dedupeID))
	} else if err = c.conn.PublishMsg(toMsg(msg)); err == nil {
		err = c.conn.FlushWithContext(sendCtx)
	}
	if err != nil {
		err = fmt.Errorf("nats %s: publish to %s: %w", c.name, msg.Topic, err)
	}
	end(err)
	return err
}

// Stop stops reading, waits for the messages in flight within the deadline
// of ctx, then disconnects.
func (c *Client) Stop(ctx context.Context) error {
	defer c.settledDone()
	c.mu.Lock()
	c.stopCancel()
	started := c.started
	c.mu.Unlock()
	if started {
		<-c.readDone
	}
	c.unregisterBacklogs()
	if c.conn == nil || c.conn.IsClosed() {
		return nil
	}

	var errs []error
	for _, s := range c.subs {
		if s.core != nil && s.core.Drain() == nil { // what was received is still handled
			select {
			case <-s.closed:
			case <-ctx.Done():
			}
		}
	}
	if started {
		for _, s := range c.subs {
			if err := s.disp.Stop(ctx); err != nil {
				errs = append(errs, err)
			}
		}
	}
	// Send the last acknowledgements, also past the deadline of ctx. Without
	// a connection the server delivers the messages again.
	if c.conn.IsConnected() {
		flushCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), flushTimeout)
		defer cancel()
		if err := c.conn.FlushWithContext(flushCtx); err != nil {
			logger.Warn(ctx, "nats flush failed: messages may be delivered again", "module", c.name, "err", err)
		}
	}
	c.conn.Close()
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("nats %s: %w", c.name, err)
	}
	return nil
}

func (c *Client) unregisterBacklogs() {
	for _, s := range c.subs {
		if s.backlog != nil {
			_ = s.backlog.Unregister() // fails only for a callback already removed
		}
	}
}

// Check reports whether the client is connected and the last read of every
// subscription succeeded.
func (c *Client) Check(context.Context) error {
	if c.conn == nil {
		return ErrNotConnected
	}
	if !c.conn.IsConnected() {
		if err := c.conn.LastError(); err != nil {
			return fmt.Errorf("%w: %w", ErrNotConnected, err)
		}
		return ErrNotConnected
	}
	for _, s := range c.subs {
		if err := s.lastErr.Load(); err != nil {
			return *err
		}
	}
	return nil
}
