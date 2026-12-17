// Package rabbitmq is the RabbitMQ adapter of the brokers contract, for AMQP
// 0-9-1: a Client, as an app module, publishes and runs the handlers of its
// subscriptions.
//
//	r := rabbitmq.New("orders",
//		rabbitmq.WithSubscription("billing.orders", handleOrder, "orders.*.created"))
//	_ = a.Register(db, r, httpServer)
//	// in a handler:
//	err := r.Publish(ctx, &brokers.Message{Topic: "orders.42.created", Payload: body})
//
// The section rabbitmq.<name> holds the URLs, the credentials, the exchange
// and the processing settings; see Config.
//
// # Publishing
//
// Publish sends a persistent message to Config.Exchange, with Message.Topic
// as the routing key, and returns once the broker confirmed it. Without an
// exchange the topic is the name of a queue. A message that no queue takes is
// ErrUnroutable, unless Mandatory is false.
//
// # Consuming
//
// A subscription reads a queue; the replicas of a service read the same one
// and split its messages. A message is acknowledged only once its handler
// returned nil, or once it was written to the dead letter queue (see the
// brokers package for retries and dead letters), and is delivered again
// otherwise. A quorum queue counts the deliveries: past MaxDeliveries the
// message goes to the dead letter queue without running the handler. Messages
// are not handled in order when there are several replicas or Concurrency is
// above 1. DeadLetter is the name of a queue, whatever the exchange.
//
// A handler, with its retries, must end within the consumer timeout of the
// broker (30 minutes by default).
//
// # Connections
//
// Publishing and consuming have a connection each, so that a broker that
// holds back publishers when it is short of memory still gets the
// acknowledgements. A lost connection is opened again, with growing pauses.
//
// # Backlog
//
// chassis.brokers.consumer.lag is the number of messages ready in the queue;
// those being handled are not in it, and the pending metric is not reported.
package rabbitmq

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/sync/errgroup"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/brokers"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger"
)

const (
	system = "rabbitmq"
	// retryWait is the pause after a failed read or dead letter.
	retryWait = time.Second
	// closeTimeout bounds giving back the messages that wait for a handler,
	// and closing a connection, in Stop.
	closeTimeout = 2 * time.Second
)

var (
	// ErrNotConnected means the client is not connected to a broker.
	ErrNotConnected = errors.New("rabbitmq: not connected")
	// ErrUnroutable means that no queue takes the published message.
	ErrUnroutable = errors.New("rabbitmq: no queue for the message")
)

type subscription struct {
	queue   string
	keys    []string
	handler brokers.Handler
	proc    *brokers.Processor
	disp    *brokers.Dispatcher
	backlog metric.Registration
	lastErr atomic.Pointer[error] // why the queue is not read, nil while it is
}

// delivery is a message to acknowledge.
type delivery struct {
	amqp.Delivery
	lost context.Context // ends when its queue is no longer read
}

// Client publishes to and consumes from RabbitMQ. It implements app.Module
// and brokers.Publisher.
type Client struct {
	name     string
	cfg      Config
	cfgSet   bool
	subs     []*subscription
	procOpts []brokers.ProcessorOption
	tp       trace.TracerProvider
	prop     propagation.TextMapPropagator

	out       *link // set by Init
	in        *link // set by Init with a subscription
	publisher *publisher
	pending   sync.Map // *brokers.Message -> *delivery

	stopCtx    context.Context // cancelled when Stop begins
	stopCancel context.CancelFunc

	mu          sync.Mutex
	started     bool
	startReturn chan struct{} // closed when Start returns
}

var (
	_ app.Module        = (*Client)(nil)
	_ brokers.Publisher = (*Client)(nil)
)

// New returns a client named name; its config section is rabbitmq.<name>.
func New(name string, opts ...Option) *Client {
	c := &Client{name: name, cfg: DefaultConfig(), startReturn: make(chan struct{})}
	c.stopCtx, c.stopCancel = context.WithCancel(context.Background())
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

// Init reads the config section, unless WithConfig was given, connects and
// checks the exchange and the queues, or creates them with Declare. It does
// not read yet: messages flow once Start runs.
func (c *Client) Init(ctx context.Context) error {
	cfg := c.cfg
	if !c.cfgSet {
		if err := config.UnmarshalKey(Section+"."+c.name, &cfg); err != nil {
			return fmt.Errorf("rabbitmq %s: %w", c.name, err)
		}
	}
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("rabbitmq %s: %w", c.name, err)
	}
	c.cfg = cfg
	if err := c.initSubscriptions(); err != nil {
		return fmt.Errorf("rabbitmq %s: %w", c.name, err)
	}
	if err := c.connect(ctx); err != nil {
		c.unregisterBacklogs()
		_ = c.disconnect() // the first error matters
		return fmt.Errorf("rabbitmq %s: %w", c.name, err)
	}
	for _, l := range c.links() {
		l.start(c.stopCtx) //nolint:contextcheck // reconnects until Stop, not only during Init
	}
	logger.Info(ctx, "rabbitmq connected", "module", c.name)
	return nil
}

func (c *Client) initSubscriptions() error {
	seen := map[string]bool{}
	for _, s := range c.subs {
		if s.queue == "" || s.handler == nil {
			return errors.New("subscription with an empty queue or a nil handler")
		}
		if seen[s.queue] {
			return fmt.Errorf("two subscriptions of the queue %s", s.queue)
		}
		seen[s.queue] = true
		if s.queue == c.cfg.DeadLetter {
			return fmt.Errorf("dead_letter is the queue %s of a subscription: its messages would be handled again", s.queue)
		}
		if len(s.keys) > 0 && c.cfg.Exchange == "" {
			return fmt.Errorf("the routing keys of the queue %s need an exchange", s.queue)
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

func (c *Client) connect(ctx context.Context) error {
	c.out = &link{module: c.name, role: "publish", cfg: &c.cfg}
	c.publisher = &publisher{link: c.out}
	if err := c.out.open(ctx); err != nil {
		return err
	}
	if len(c.subs) > 0 {
		c.in = &link{module: c.name, role: "consume", cfg: &c.cfg}
		if err := c.in.open(ctx); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, c.cfg.ConnectTimeout)
	defer cancel()
	if err := within(ctx, func() error { return c.ensureTopology(ctx) }); err != nil {
		return err
	}
	for _, s := range c.subs {
		var err error
		if s.backlog, err = s.proc.RegisterBacklog(c.queryBacklog(s.queue)); err != nil {
			return err
		}
	}
	return nil
}

func (c *Client) links() []*link {
	if c.in == nil {
		return []*link{c.out}
	}
	return []*link{c.out, c.in}
}

// ensureTopology checks that the exchange and the queues exist, or creates
// them with Declare.
func (c *Client) ensureTopology(ctx context.Context) error {
	conn, err := c.out.current()
	if err != nil {
		return err
	}
	if c.cfg.Exchange != "" {
		if err := c.ensure(ctx, conn, "exchange", c.cfg.Exchange, func(ch *amqp.Channel, passive bool) error {
			declare := ch.ExchangeDeclare
			if passive {
				declare = ch.ExchangeDeclarePassive
			}
			return declare(c.cfg.Exchange, c.cfg.ExchangeType, true, false, false, false, nil)
		}); err != nil {
			return err
		}
	}
	queues := make([]string, 0, len(c.subs)+1)
	for _, s := range c.subs {
		queues = append(queues, s.queue)
	}
	if c.cfg.DeadLetter != "" {
		queues = append(queues, c.cfg.DeadLetter)
	}
	for _, queue := range queues {
		if err := c.ensure(ctx, conn, "queue", queue, func(ch *amqp.Channel, passive bool) error {
			declare := ch.QueueDeclare
			if passive {
				declare = ch.QueueDeclarePassive
			}
			_, err := declare(queue, true, false, false, false, amqp.Table{amqp.QueueTypeArg: c.cfg.QueueType})
			return err //nolint:wrapcheck // wrapped by ensure
		}); err != nil {
			return err
		}
	}
	if !c.cfg.Declare {
		return nil
	}
	return onChannel(conn, func(ch *amqp.Channel) error {
		for _, s := range c.subs {
			for _, key := range s.keys {
				if err := ch.QueueBind(s.queue, key, c.cfg.Exchange, false, nil); err != nil {
					return fmt.Errorf("bind queue %s with %s: %w", s.queue, key, err)
				}
			}
		}
		return nil
	})
}

// ensure runs declare to check that an exchange or a queue exists, and then
// to create it when it does not and Declare is set.
func (c *Client) ensure(ctx context.Context, conn *amqp.Connection, kind, name string,
	declare func(ch *amqp.Channel, passive bool) error,
) error {
	// The broker closes the channel of a failed call, so each has its own.
	err := onChannel(conn, func(ch *amqp.Channel) error { return declare(ch, true) })
	var amqpErr *amqp.Error
	if err == nil {
		return nil
	}
	if !errors.As(err, &amqpErr) || amqpErr.Code != amqp.NotFound {
		return fmt.Errorf("%s %s: %w", kind, name, err)
	}
	if !c.cfg.Declare {
		return fmt.Errorf("%s %s does not exist: create it or set declare", kind, name)
	}
	if err := onChannel(conn, func(ch *amqp.Channel) error { return declare(ch, false) }); err != nil {
		return fmt.Errorf("create %s %s: %w", kind, name, err)
	}
	logger.Info(ctx, "rabbitmq "+kind+" created", "module", c.name, kind, name)
	return nil
}

// onChannel runs fn on a channel of its own.
func onChannel(conn *amqp.Connection, fn func(ch *amqp.Channel) error) error {
	ch, err := conn.Channel()
	if err != nil {
		return fmt.Errorf("open channel: %w", err)
	}
	defer func() { _ = ch.Close() }() // closed already when fn failed
	return fn(ch)
}

func (c *Client) queryBacklog(queue string) func(context.Context) (brokers.Backlog, error) {
	return func(ctx context.Context) (brokers.Backlog, error) {
		// On the way out of the closure: fn may still run once ctx ended.
		messages := make(chan int, 1)
		err := within(ctx, func() error {
			conn, err := c.in.current()
			if err != nil {
				return err
			}
			return onChannel(conn, func(ch *amqp.Channel) error {
				q, err := ch.QueueDeclarePassive(queue, true, false, false, false, nil)
				messages <- q.Messages
				return err //nolint:wrapcheck // wrapped below
			})
		})
		if err != nil {
			return brokers.Backlog{}, fmt.Errorf("queue %s: %w", queue, err)
		}
		return brokers.Backlog{Destination: queue, Lag: int64(<-messages), LagKnown: true}, nil
	}
}

// Start reads the queues and runs their handlers until Stop.
func (c *Client) Start(ctx context.Context, ready func()) error {
	c.mu.Lock()
	if c.stopCtx.Err() != nil { // stopped before it started
		c.mu.Unlock()
		ready()
		return nil
	}
	c.started = true
	c.mu.Unlock()
	defer close(c.startReturn)

	readCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(c.stopCtx, cancel)() //nolint:contextcheck // ends with Stop, not with ctx
	g := new(errgroup.Group)
	for _, s := range c.subs {
		s.disp.Start(ctx)
		g.Go(app.Safe(func() error { c.read(readCtx, s); return nil }))
	}
	if len(c.subs) > 0 {
		logger.Info(ctx, "consumer started", "module", c.name, "queues", len(c.subs))
	}
	ready()
	<-readCtx.Done()
	return g.Wait() //nolint:wrapcheck // panics recovered by app.Safe
}

// read reads the queue of s until ctx ends. It starts again after an error,
// such as a lost connection or a queue that was deleted.
func (c *Client) read(ctx context.Context, s *subscription) {
	for ctx.Err() == nil {
		err := c.readOnce(ctx, s)
		if ctx.Err() != nil {
			return
		}
		err = fmt.Errorf("rabbitmq %s: queue %s: %w", c.name, s.queue, err)
		if s.lastErr.Swap(&err) == nil { // once, not at every attempt
			logger.Warn(ctx, "consumer read failed, trying again", "module", c.name, "err", err)
		}
		pause(ctx, retryWait)
	}
}

// readOnce reads the queue of s on a new channel. It leaves the channel open
// when ctx ends: the handlers still acknowledge on it.
func (c *Client) readOnce(ctx context.Context, s *subscription) error {
	conn, err := c.in.current()
	if err != nil {
		return err
	}
	ch, err := conn.Channel()
	if err != nil {
		return fmt.Errorf("open channel: %w", err)
	}
	lost, lose := context.WithCancel(context.WithoutCancel(ctx))
	defer lose()
	fail := func(err error) error {
		_ = ch.Close() // closed already when the broker did it
		return err
	}
	closed := ch.NotifyClose(make(chan *amqp.Error, 1))
	// No more messages than handlers wait here: the others can go to another
	// replica.
	if err := ch.Qos(c.cfg.Concurrency, 0, false); err != nil {
		return fail(fmt.Errorf("qos: %w", err))
	}
	tag := c.name + "-" + brokers.NewID()
	deliveries, err := ch.Consume(s.queue, tag, false, false, false, false, nil)
	if err != nil {
		return fail(fmt.Errorf("consume: %w", err))
	}
	if s.lastErr.Swap(nil) != nil {
		logger.Info(ctx, "consumer reads again", "module", c.name, "queue", s.queue)
	}
	for {
		select {
		case <-ctx.Done():
			c.giveBack(ctx, ch, tag, deliveries)
			return nil
		case d, ok := <-deliveries:
			if !ok {
				select {
				case err := <-closed:
					if err != nil {
						return fail(err)
					}
					return fail(amqp.ErrClosed)
				default:
					return fail(errors.New("cancelled by the broker: the queue was deleted or moved"))
				}
			}
			c.receive(ctx, s, &delivery{Delivery: d, lost: lost})
		}
	}
}

// giveBack ends the consumer and returns the messages no handler has taken
// to the queue, for another replica. What it misses goes back when the
// connection is closed.
func (c *Client) giveBack(ctx context.Context, ch *amqp.Channel, tag string, deliveries <-chan amqp.Delivery) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeTimeout)
	defer cancel()
	err := within(ctx, func() error {
		if err := ch.Cancel(tag, false); err != nil {
			return err //nolint:wrapcheck // logged below
		}
		for d := range deliveries { // ends after the last one that was sent
			if err := d.Nack(false, true); err != nil {
				return err //nolint:wrapcheck // logged below
			}
		}
		return nil
	})
	if err != nil && !errors.Is(err, amqp.ErrClosed) {
		logger.Warn(ctx, "rabbitmq consumer cancel failed", "module", c.name, "err", err)
	}
}

// receive hands d to a handler of s, or gives it back when stopping.
func (c *Client) receive(ctx context.Context, s *subscription, d *delivery) {
	msg := fromDelivery(&d.Delivery)
	c.pending.Store(msg, d)
	if msg.Delivery > c.cfg.MaxDeliveries && ctx.Err() == nil {
		c.poison(ctx, s, msg)
		return
	}
	if err := s.disp.Submit(ctx, msg); err != nil {
		c.settle(ctx, s, msg, brokers.Abandon, err)
	}
}

// poison dead-letters a message delivered too often, without the handler.
func (c *Client) poison(ctx context.Context, s *subscription, msg *brokers.Message) {
	err := fmt.Errorf("delivered %d times, more than max_deliveries %d", msg.Delivery, c.cfg.MaxDeliveries)
	outcome := brokers.Drop
	if c.cfg.DeadLetter != "" {
		outcome = brokers.DeadLetter
	}
	logger.Error(ctx, "message delivered too often, not handled", "module", c.name,
		"message_id", msg.ID, "outcome", outcome.String(), "err", err)
	c.settle(ctx, s, msg, outcome, err)
}

// settle acknowledges msg, after writing it to the dead letter queue if
// needed, or gives it back to its queue.
func (c *Client) settle(ctx context.Context, s *subscription, msg *brokers.Message, outcome brokers.Outcome, cause error) {
	v, ok := c.pending.LoadAndDelete(msg)
	if !ok {
		return
	}
	d, _ := v.(*delivery) //nolint:errcheck // always a *delivery
	if outcome == brokers.DeadLetter && !c.deadLetter(ctx, s, msg, d, cause) {
		outcome = brokers.Abandon
	}
	var err error
	if outcome == brokers.Abandon {
		err = d.Nack(false, true)
	} else {
		err = d.Ack(false)
	}
	if err != nil {
		logger.Error(ctx, "rabbitmq ack failed: the message is delivered again", "module", c.name,
			"topic", msg.Topic, "message_id", msg.ID, "err", err)
	}
}

// deadLetter writes msg to the dead letter queue, again and again until it
// succeeds, the client stops or the channel of the message is lost, after
// which the broker delivers it again.
// Giving it back instead would count deliveries up to the limit of the queue,
// where the broker drops the message.
func (c *Client) deadLetter(ctx context.Context, s *subscription, msg *brokers.Message, d *delivery, cause error) bool {
	ctx = context.WithoutCancel(ctx) // publish has its own timeout
	dl := s.proc.DeadLetterMessage(msg, cause)
	for {
		err := c.publish(ctx, "", true, dl)
		if err == nil {
			return true
		}
		logger.Error(ctx, "dead letter publish failed, trying again", "module", c.name,
			"topic", msg.Topic, "message_id", msg.ID, "err", err)
		pause(c.stopCtx, retryWait) //nolint:contextcheck // ends with Stop, not with ctx
		if c.stopCtx.Err() != nil || d.lost.Err() != nil {
			return false
		}
	}
}

// Publish publishes msg to the exchange with the routing key msg.Topic and
// returns once the broker confirmed it. It sets msg.ID if it was empty. After
// a timeout it is not known whether the message was queued: publishing it
// again may make a duplicate, with the same ID.
func (c *Client) Publish(ctx context.Context, msg *brokers.Message) error {
	return c.publish(ctx, c.cfg.Exchange, c.cfg.Mandatory, msg)
}

func (c *Client) publish(ctx context.Context, exchange string, mandatory bool, msg *brokers.Message) error {
	if msg.Topic == "" {
		return errors.New("rabbitmq: publish: empty topic")
	}
	if c.publisher == nil {
		return fmt.Errorf("rabbitmq %s: publish to %s: %w", c.name, msg.Topic, ErrNotConnected)
	}
	if msg.ID == "" {
		msg.ID = brokers.NewID()
	}
	ctx, end := brokers.StartPublish(ctx, system, msg, c.tp, c.prop)
	sendCtx, cancel := context.WithTimeout(ctx, c.cfg.PublishTimeout)
	defer cancel()
	err := c.publisher.publish(sendCtx, exchange, msg.Topic, mandatory, toPublishing(msg))
	if err != nil {
		err = fmt.Errorf("rabbitmq %s: publish to %s: %w", c.name, msg.Topic, err)
	}
	end(err)
	return err
}

// Stop stops reading, waits for the messages in flight within the deadline
// of ctx, then disconnects.
func (c *Client) Stop(ctx context.Context) error {
	c.mu.Lock()
	c.stopCancel()
	started := c.started
	c.mu.Unlock()
	if started {
		<-c.startReturn
	}
	c.unregisterBacklogs()
	var errs []error
	if started {
		for _, s := range c.subs {
			if err := s.disp.Stop(ctx); err != nil {
				errs = append(errs, err)
			}
		}
	}
	if err := c.disconnect(); err != nil {
		logger.Warn(ctx, "rabbitmq disconnect failed", "module", c.name, "err", err)
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("rabbitmq %s: %w", c.name, err)
	}
	return nil
}

// disconnect closes the connections that are open.
func (c *Client) disconnect() error {
	if c.out == nil {
		return nil
	}
	var errs []error
	for _, l := range c.links() {
		errs = append(errs, l.close(closeTimeout))
	}
	return errors.Join(errs...)
}

func (c *Client) unregisterBacklogs() {
	for _, s := range c.subs {
		if s.backlog != nil {
			_ = s.backlog.Unregister() // fails only for a callback already removed
		}
	}
}

// Check reports whether the client is connected and reads every queue.
func (c *Client) Check(context.Context) error {
	if c.out == nil {
		return ErrNotConnected
	}
	for _, l := range c.links() {
		if _, err := l.current(); err != nil {
			return err
		}
	}
	for _, s := range c.subs {
		if err := s.lastErr.Load(); err != nil {
			return *err
		}
	}
	return nil
}
