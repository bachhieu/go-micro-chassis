// Package kafka is the Apache Kafka adapter of the brokers contract: a
// Client is one cluster, as an app module, that publishes and runs the
// handlers of its subscriptions.
//
//	k := kafka.New("orders",
//		kafka.WithSubscription("orders.events", handleOrderEvent))
//	_ = a.Register(db, k, httpServer)
//	// in a handler:
//	err := k.Publish(ctx, &brokers.Message{Topic: "orders.events", Key: orderID, Payload: body})
//
// The section kafka.<name> holds the brokers, the credentials, the consumer
// group and the processing settings; see Config.
//
// # Publishing
//
// Publish returns once all in-sync replicas have the message. Messages with
// the same Message.Key go to the same partition and stay in order. Headers
// are record headers; Message.ID is the "message-id" header.
//
// # Consuming
//
// The offset of a message is committed only once its handler returned nil,
// or once it was written to the dead letter topic (see the brokers package
// for retries and dead letters), and only when every earlier message of the
// partition is done too. Commits run every second, when partitions move and
// on Stop. With Concurrency 1 the messages of a partition are handled in
// order; above 1 they are not.
//
// While the dead letter topic cannot be written, the message is kept and
// tried again: its partition does not move on.
//
// When replicas come and go, Kafka moves partitions between them. A message
// in progress in a partition that moved is handled again by its new owner,
// so duplicates are normal during a deployment: handlers must be
// idempotent. The same holds for a handler cancelled by the shutdown
// deadline, and for what was handled since the last commit when a process
// crashes.
//
// Kafka does not count deliveries: Message.Delivery is 0, and a message
// that crashes its process is not dead-lettered.
//
// The subscriptions of a client are read in turn: one whose handlers are
// all busy holds back the others. Use two clients to keep them apart.
//
// # Backlog
//
// chassis.brokers.consumer.lag is the distance of the group's committed
// offsets from the end of the topic, the messages in progress included.
// Kafka does not know the pending ones.
package kafka

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/brokers"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger"
)

const (
	system = "kafka"
	// pollRecords is the most records taken from the fetch buffer at once.
	pollRecords = 100
	// pollTimeout ends a poll of idle topics; one that ends without an error
	// shows that the consumer works again.
	pollTimeout = 5 * time.Second
	// commitInterval is how often the marked offsets are committed.
	commitInterval = time.Second
	// leaveTimeout bounds the last commit and leaving the group, in Stop.
	leaveTimeout = 3 * time.Second
	// retryWait is the pause after a failed poll or dead letter.
	retryWait = time.Second
)

// ErrNotConnected means the client has not been initialized.
var ErrNotConnected = errors.New("kafka: not connected")

type subscription struct {
	topic   string
	handler brokers.Handler
	proc    *brokers.Processor
	disp    *brokers.Dispatcher
	backlog metric.Registration
}

// Client publishes to and consumes from a Kafka cluster. It implements
// app.Module and brokers.Publisher.
type Client struct {
	name     string
	cfg      Config
	cfgSet   bool
	subs     []*subscription
	procOpts []brokers.ProcessorOption
	tp       trace.TracerProvider
	prop     propagation.TextMapPropagator

	producer *kgo.Client // set by Init
	admin    *kadm.Client
	consumer *kgo.Client // set by Start, with a subscription only
	offsets  *offsets
	pending  sync.Map              // *brokers.Message -> *tracked
	lastErr  atomic.Pointer[error] // last poll error, nil once a poll succeeds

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

// New returns a client named name; its config section is kafka.<name>.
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

// Init reads the config section, unless WithConfig was given, connects to
// the cluster and checks the topics, or creates them with Declare. It does
// not join the consumer group yet: messages flow once Start runs.
func (c *Client) Init(ctx context.Context) error {
	cfg := c.cfg
	if !c.cfgSet {
		if err := config.UnmarshalKey(Section+"."+c.name, &cfg); err != nil {
			return fmt.Errorf("kafka %s: %w", c.name, err)
		}
	}
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("kafka %s: %w", c.name, err)
	}
	if len(c.subs) > 0 && cfg.Group == "" {
		return fmt.Errorf("kafka %s: group is required with a subscription", c.name)
	}
	c.cfg = cfg
	if err := c.initSubscriptions(); err != nil {
		return fmt.Errorf("kafka %s: %w", c.name, err)
	}

	producer, err := kgo.NewClient(append(cfg.connOptions(),
		kgo.ProducerLinger(0), // Publish waits for each message
		kgo.RecordDeliveryTimeout(cfg.PublishTimeout),
	)...)
	if err != nil {
		return fmt.Errorf("kafka %s: %w", c.name, err)
	}
	admin := kadm.NewClient(producer)
	initCtx, cancel := context.WithTimeout(ctx, cfg.ConnectTimeout)
	defer cancel()
	if err := producer.Ping(initCtx); err != nil {
		producer.Close()
		return fmt.Errorf("kafka %s: connect: %w", c.name, err)
	}
	if err := c.ensureTopics(initCtx, admin); err != nil {
		producer.Close()
		return fmt.Errorf("kafka %s: %w", c.name, err)
	}
	for _, s := range c.subs {
		if s.backlog, err = s.proc.RegisterBacklog(c.queryBacklog(s.topic)); err != nil {
			c.unregisterBacklogs()
			producer.Close()
			return fmt.Errorf("kafka %s: %w", c.name, err)
		}
	}
	c.producer, c.admin = producer, admin
	logger.Info(ctx, "kafka connected", "module", c.name)
	return nil
}

func (c *Client) initSubscriptions() error {
	seen := map[string]bool{}
	for _, s := range c.subs {
		if s.topic == "" || s.handler == nil {
			return errors.New("subscription with an empty topic or a nil handler")
		}
		if seen[s.topic] {
			return fmt.Errorf("topic %s has two subscriptions", s.topic)
		}
		seen[s.topic] = true
		if s.topic == c.cfg.DeadLetter {
			return errors.New("dead_letter must differ from the subscribed topics")
		}
		proc, err := brokers.NewProcessor(system, c.name, s.handler, c.cfg.ConsumerConfig, c.procOpts...)
		if err != nil {
			return err
		}
		s.proc, s.disp = proc, brokers.NewDispatcher(proc, c.settle)
	}
	return nil
}

// ensureTopics checks that the topics the client consumes from and
// dead-letters to exist, or creates them with Declare.
func (c *Client) ensureTopics(ctx context.Context, admin *kadm.Client) error {
	if len(c.subs) == 0 {
		return nil
	}
	names := make([]string, 0, len(c.subs)+1)
	for _, s := range c.subs {
		names = append(names, s.topic)
	}
	if c.cfg.DeadLetter != "" {
		names = append(names, c.cfg.DeadLetter)
	}
	topics, err := admin.ListTopics(ctx, names...)
	if err != nil {
		return fmt.Errorf("list topics: %w", err)
	}
	for _, name := range names {
		err := topics[name].Err
		switch {
		case err == nil && topics.Has(name):
		case err != nil && !errors.Is(err, kerr.UnknownTopicOrPartition):
			return fmt.Errorf("topic %s: %w", name, err)
		case !c.cfg.Declare:
			return fmt.Errorf("topic %s does not exist: create it or set declare", name)
		default:
			_, err := admin.CreateTopic(ctx, c.cfg.Partitions, c.cfg.Replicas, nil, name)
			if err != nil && !errors.Is(err, kerr.TopicAlreadyExists) { // by another replica
				return fmt.Errorf("create topic %s: %w", name, err)
			}
			logger.Info(ctx, "kafka topic created", "module", c.name, "topic", name)
		}
	}
	return nil
}

func (c *Client) queryBacklog(topic string) func(context.Context) (brokers.Backlog, error) {
	return func(ctx context.Context) (brokers.Backlog, error) {
		lags, err := c.admin.Lag(ctx, c.cfg.Group)
		if err != nil {
			return brokers.Backlog{}, fmt.Errorf("group lag: %w", err)
		}
		lag := lags[c.cfg.Group]
		if err := lag.Error(); err != nil {
			return brokers.Backlog{}, fmt.Errorf("group lag: %w", err)
		}
		total, known := int64(0), len(lag.Lag[topic]) > 0
		for _, p := range lag.Lag[topic] {
			if p.Err != nil {
				return brokers.Backlog{}, fmt.Errorf("lag of partition %d: %w", p.Partition, p.Err)
			}
			total += p.Lag
		}
		return brokers.Backlog{Destination: topic, Lag: total, LagKnown: known}, nil
	}
}

// Start joins the consumer group and runs the handlers until Stop.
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

	if len(c.subs) == 0 {
		ready()
		select {
		case <-c.stopCtx.Done():
		case <-ctx.Done():
		}
		return nil
	}
	if err := c.join(); err != nil {
		return fmt.Errorf("kafka %s: %w", c.name, err)
	}
	for _, s := range c.subs {
		s.disp.Start(ctx)
	}
	logger.Info(ctx, "consumer started", "module", c.name, "group", c.cfg.Group, "topics", len(c.subs))
	ready()

	pollCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(c.stopCtx, cancel)() //nolint:contextcheck // ends with Stop, not with ctx
	c.poll(pollCtx)
	return nil
}

// join creates the client of the consumer group.
func (c *Client) join() error {
	subs := make([]string, len(c.subs))
	for i, s := range c.subs {
		subs[i] = s.topic
	}
	start := kgo.NewOffset().AtStart()
	if c.cfg.Start == StartLatest {
		start = kgo.NewOffset().AtEnd()
	}
	c.offsets = newOffsets(func(r *kgo.Record) { c.consumer.MarkCommitRecords(r) })
	consumer, err := kgo.NewClient(append(c.cfg.connOptions(),
		kgo.ConsumerGroup(c.cfg.Group),
		kgo.ConsumeTopics(subs...),
		kgo.ConsumeResetOffset(start),
		kgo.AutoCommitMarks(),
		kgo.AutoCommitInterval(commitInterval),
		// Between a poll and AllowRebalance no partition moves, so that every
		// record is tracked before its partition can be revoked.
		kgo.BlockRebalanceOnPoll(),
		kgo.OnPartitionsRevoked(func(ctx context.Context, cl *kgo.Client, lost map[string][]int32) {
			c.offsets.revoke(lost)
			if err := cl.CommitMarkedOffsets(ctx); err != nil {
				logger.Warn(ctx, "kafka commit failed: messages will be handled again", "module", c.name, "err", err)
			}
		}),
		kgo.OnPartitionsLost(func(_ context.Context, _ *kgo.Client, lost map[string][]int32) {
			c.offsets.revoke(lost)
		}),
	)...)
	if err != nil {
		return fmt.Errorf("join group %s: %w", c.cfg.Group, err)
	}
	c.consumer = consumer
	return nil
}

// poll hands the fetched records to the handlers until ctx ends.
func (c *Client) poll(ctx context.Context) {
	bySub := make(map[string]*subscription, len(c.subs))
	for _, s := range c.subs {
		bySub[s.topic] = s
	}
	for ctx.Err() == nil {
		pollCtx, cancel := context.WithTimeout(ctx, pollTimeout)
		fetches := c.consumer.PollRecords(pollCtx, pollRecords)
		cancel()
		records := fetches.Records()
		batch := make([]*tracked, len(records))
		for i, r := range records {
			batch[i] = c.offsets.add(r)
		}
		c.consumer.AllowRebalance()
		if ctx.Err() != nil {
			return // the records are read again by the next consumer
		}

		failed := c.pollError(ctx, fetches)
		for _, t := range batch {
			if c.offsets.isRevoked(t) {
				continue
			}
			msg := fromRecord(t.record)
			c.pending.Store(msg, t)
			if err := bySub[t.record.Topic].disp.Submit(ctx, msg); err != nil {
				c.pending.Delete(msg)
				return // stopping
			}
		}
		if failed {
			wait(ctx, retryWait)
		}
	}
}

// pollError keeps and logs the first error of a poll.
func (c *Client) pollError(ctx context.Context, fetches kgo.Fetches) bool {
	var first error
	fetches.EachError(func(topic string, partition int32, err error) {
		if first != nil || errors.Is(err, context.DeadlineExceeded) { // nothing to read
			return
		}
		if topic != "" {
			err = fmt.Errorf("topic %s partition %d: %w", topic, partition, err)
		}
		first = fmt.Errorf("kafka %s: poll: %w", c.name, err)
	})
	if first == nil {
		c.lastErr.Store(nil)
		return false
	}
	c.lastErr.Store(&first)
	logger.Warn(ctx, "consumer poll failed", "module", c.name, "err", first)
	return true
}

// settle marks the offset of msg, after writing it to the dead letter topic
// if needed. An abandoned message keeps the offset of its partition where it
// is.
func (c *Client) settle(ctx context.Context, msg *brokers.Message, outcome brokers.Outcome, cause error) {
	v, ok := c.pending.LoadAndDelete(msg)
	if !ok {
		return
	}
	t, _ := v.(*tracked) //nolint:errcheck // always a *tracked
	switch outcome {
	case brokers.Abandon:
		return
	case brokers.DeadLetter:
		if !c.deadLetter(ctx, msg, t, cause) {
			return
		}
	}
	c.offsets.finish(t)
}

// deadLetter writes msg to the dead letter topic, again and again until it
// succeeds, the client stops or the partition moves. Skipping the message
// would either lose it or block the commits of its partition for good.
func (c *Client) deadLetter(ctx context.Context, msg *brokers.Message, t *tracked, cause error) bool {
	ctx = context.WithoutCancel(ctx) // Publish has its own timeout
	var dl *brokers.Message
	for _, s := range c.subs {
		if s.topic == msg.Topic {
			dl = s.proc.DeadLetterMessage(msg, cause)
		}
	}
	for {
		err := c.Publish(ctx, dl)
		if err == nil {
			return true
		}
		logger.Error(ctx, "dead letter publish failed, trying again",
			"module", c.name, "topic", msg.Topic, "message_id", msg.ID, "err", err)
		wait(c.stopCtx, retryWait) //nolint:contextcheck // ends with Stop, not with ctx
		if c.stopCtx.Err() != nil || c.offsets.isRevoked(t) {
			return false
		}
	}
}

// produce writes r within PublishTimeout. The client does not give up on a
// record it has sent and that was not answered, whatever the context, so the
// timeout is kept here.
func (c *Client) produce(ctx context.Context, r *kgo.Record) error {
	ctx, cancel := context.WithTimeout(ctx, c.cfg.PublishTimeout)
	defer cancel()
	result := make(chan error, 1)
	c.producer.Produce(ctx, r, func(_ *kgo.Record, err error) { result <- err })
	select {
	case err := <-result:
		return err //nolint:wrapcheck // wrapped by Publish
	case <-ctx.Done():
		return fmt.Errorf("no answer from the broker: %w", ctx.Err())
	}
}

// Publish writes msg to msg.Topic and returns once all in-sync replicas have
// it. It sets msg.ID, and the "message-id" header, if msg.ID was empty. After
// a timeout it is not known whether the message was written: publishing it
// again may make a duplicate, with the same ID.
func (c *Client) Publish(ctx context.Context, msg *brokers.Message) error {
	if msg.Topic == "" {
		return errors.New("kafka: publish: empty topic")
	}
	if c.producer == nil {
		return fmt.Errorf("kafka %s: publish to %s: %w", c.name, msg.Topic, ErrNotConnected)
	}
	if msg.ID == "" {
		msg.ID = brokers.NewID()
	}
	ctx, end := brokers.StartPublish(ctx, system, msg, c.tp, c.prop)
	msg.SetHeader(brokers.HeaderMessageID, msg.ID)
	err := c.produce(ctx, toRecord(msg))
	if err != nil {
		err = fmt.Errorf("kafka %s: publish to %s: %w", c.name, msg.Topic, err)
	}
	end(err)
	return err
}

// Stop stops fetching, waits for the messages in flight within the deadline
// of ctx, commits their offsets, then leaves the group and disconnects.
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
	if c.consumer != nil {
		for _, s := range c.subs {
			if err := s.disp.Stop(ctx); err != nil {
				errs = append(errs, err)
			}
		}
		c.leave(ctx)
		c.consumer = nil
	}
	if c.producer != nil {
		c.producer.Close()
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("kafka %s: %w", c.name, err)
	}
	return nil
}

// leave commits the last offsets and leaves the group, for leaveTimeout at
// most and also past the deadline of ctx: the group waits 45s for a member
// that does not leave before it gives its partitions to another one. A
// failure costs duplicates, not messages, so it is only logged.
func (c *Client) leave(ctx context.Context) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), leaveTimeout)
	defer cancel()
	err := c.consumer.CommitMarkedOffsets(ctx)
	if err == nil {
		err = c.consumer.LeaveGroupContext(ctx)
	}
	if err != nil {
		logger.Warn(ctx, "leaving the consumer group failed: messages may be handled again",
			"module", c.name, "group", c.cfg.Group, "err", err)
	}
	c.consumer.CloseAllowingRebalance()
}

func (c *Client) unregisterBacklogs() {
	for _, s := range c.subs {
		if s.backlog != nil {
			_ = s.backlog.Unregister() // fails only for a callback already removed
		}
	}
}

// Check reports whether a broker answers and the last poll succeeded.
func (c *Client) Check(ctx context.Context) error {
	if c.producer == nil {
		return ErrNotConnected
	}
	if err := c.producer.Ping(ctx); err != nil {
		return fmt.Errorf("kafka %s: %w", c.name, err)
	}
	if err := c.lastErr.Load(); err != nil {
		return *err
	}
	return nil
}

// wait waits for d or the end of ctx.
func wait(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}
