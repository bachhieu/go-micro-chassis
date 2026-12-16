// Package redisstream is the Redis Streams adapter of the messaging
// contract: a Consumer that reads a stream in a consumer group, as an app
// module, and a Publisher.
//
//	_ = redb.InstallClientManager()
//	c := redisstream.NewConsumer("order-events", handleOrderEvent)
//	_ = a.Register(redisManager, c, httpServer) // redb first
//
//	pub, _ := redisstream.NewPublisher(redisClient)
//	_ = pub.Publish(ctx, &messaging.Message{Topic: "orders.events", Payload: body})
//
// The consumer section, consumers.<name>, names the redb client, the
// stream and the group; see Config.
//
// # Semantics
//
// Entries are read with XREADGROUP and acknowledged with XACK once the
// handler returned nil (see the messaging package for retries and dead
// letters). An entry whose consumer crashed or stopped stays pending: after
// ClaimIdle another replica claims it (XPENDING, XCLAIM) and handles it
// again, so the handler must be idempotent. A claimed entry delivered
// MaxDeliveries times goes to the dead letter stream without running the
// handler. A dead letter is written with XADD and acknowledged with XACK
// in one MULTI transaction.
//
// # Backlog
//
// Each collection of the metrics runs XINFO GROUPS and reports the group's
// lag (entries not yet delivered to the group; Redis 7 or later, and only
// when Redis can compute it) and pending entries (delivered, not
// acknowledged) as chassis.messaging.consumer.lag and .pending; see
// messaging.Processor.RegisterBacklog.
package redisstream

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
	"go.opentelemetry.io/otel/metric"
	"golang.org/x/sync/errgroup"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/database/redb"
	"github.com/bachhieu/go-micro-chassis/logger"
	"github.com/bachhieu/go-micro-chassis/messaging"
)

// retryWait is the pause after a failed read or claim.
const retryWait = time.Second

// Consumer consumes a stream in a consumer group. It implements
// app.Module.
type Consumer struct {
	name     string
	handler  messaging.Handler
	cfg      Config
	cfgSet   bool
	log      logger.Logger
	client   redis.UniversalClient // WithClient, else redb.GetClient in Init
	procOpts []messaging.ProcessorOption

	proc    *messaging.Processor
	disp    *messaging.Dispatcher
	lastErr atomic.Pointer[error] // last read or claim error, nil once one succeeds
	backlog metric.Registration   // the backlog metrics, set by Init

	mu       sync.Mutex
	started  bool
	stopping chan struct{} // closed when Stop begins
	fetching chan struct{} // closed when Start returns
}

var _ app.Module = (*Consumer)(nil)

// Option configures a Consumer.
type Option func(*Consumer)

// WithConfig sets the config and skips the config section.
func WithConfig(c Config) Option {
	return func(cs *Consumer) { cs.cfg, cs.cfgSet = c, true }
}

// WithLogger sets the logger; the default is logger.Default().
func WithLogger(l logger.Logger) Option {
	return func(cs *Consumer) {
		if l != nil {
			cs.log = l
		}
	}
}

// WithClient reads with client instead of the redb client named in the
// config.
func WithClient(client redis.UniversalClient) Option {
	return func(cs *Consumer) { cs.client = client }
}

// WithProcessorOptions sets the tracer provider, meter provider, ... of
// the message processing.
func WithProcessorOptions(opts ...messaging.ProcessorOption) Option {
	return func(cs *Consumer) { cs.procOpts = append(cs.procOpts, opts...) }
}

// NewConsumer returns a consumer named name that runs handler on every
// entry; its config section is consumers.<name>.
func NewConsumer(name string, handler messaging.Handler, opts ...Option) *Consumer {
	c := &Consumer{
		name: name, handler: handler, cfg: DefaultConfig(), log: logger.Default(),
		stopping: make(chan struct{}), fetching: make(chan struct{}),
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// Name returns the consumer name.
func (c *Consumer) Name() string { return c.name }

// Category returns "messaging".
func (*Consumer) Category() string { return "messaging" }

// Validate does nothing: Init reads and validates the config.
func (*Consumer) Validate(context.Context) error { return nil }

// Init reads the config section, unless WithConfig was given, gets the
// redb client and creates the stream and the group if they do not exist.
func (c *Consumer) Init(ctx context.Context) error {
	cfg := c.cfg
	if !c.cfgSet {
		if err := config.UnmarshalKey(Section+"."+c.name, &cfg); err != nil && !errors.Is(err, config.ErrNotInitialized) {
			return fmt.Errorf("redisstream %s: %w", c.name, err)
		}
	}
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("redisstream %s: %w", c.name, err)
	}
	cfg = cfg.withConsumer()

	if c.client == nil {
		client, err := redb.GetClient(cfg.Client)
		if err != nil {
			return fmt.Errorf("redisstream %s: %w", c.name, err)
		}
		c.client = client
	}
	err := c.client.XGroupCreateMkStream(ctx, cfg.Stream, cfg.Group, cfg.StartID).Err()
	if err != nil && !strings.HasPrefix(err.Error(), "BUSYGROUP") {
		return fmt.Errorf("redisstream %s: create group %s on %s: %w", c.name, cfg.Group, cfg.Stream, err)
	}

	proc, err := messaging.NewProcessor(system, c.name, c.handler, cfg.ConsumerConfig,
		append([]messaging.ProcessorOption{messaging.WithLogger(c.log)}, c.procOpts...)...)
	if err != nil {
		return fmt.Errorf("redisstream %s: %w", c.name, err)
	}
	backlog, err := proc.RegisterBacklog(c.queryBacklog)
	if err != nil {
		return fmt.Errorf("redisstream %s: %w", c.name, err)
	}
	c.cfg, c.proc, c.backlog = cfg, proc, backlog
	c.disp = messaging.NewDispatcher(proc, c.settle)
	return nil
}

// queryBacklog reads the lag and pending count of the group (XINFO GROUPS).
func (c *Consumer) queryBacklog(ctx context.Context) (messaging.Backlog, error) {
	groups, err := c.client.XInfoGroups(ctx, c.cfg.Stream).Result()
	if err != nil {
		return messaging.Backlog{}, fmt.Errorf("xinfo groups %s: %w", c.cfg.Stream, err)
	}
	for _, g := range groups {
		if g.Name == c.cfg.Group {
			return messaging.Backlog{Destination: c.cfg.Stream, Lag: g.Lag, LagKnown: g.Lag >= 0, Pending: g.Pending}, nil
		}
	}
	return messaging.Backlog{}, fmt.Errorf("group %s not found on %s", c.cfg.Group, c.cfg.Stream)
}

// Start reads and claims entries until Stop, and returns once they are
// settled.
func (c *Consumer) Start(ctx context.Context, ready func()) error {
	c.mu.Lock()
	select {
	case <-c.stopping: // stopped before it started
		c.mu.Unlock()
		ready()
		return nil
	default:
	}
	c.started = true
	c.mu.Unlock()
	defer close(c.fetching)

	c.disp.Start(ctx)
	fetchCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-c.stopping:
		case <-fetchCtx.Done():
		}
		cancel()
	}()

	g := new(errgroup.Group)
	g.Go(app.Safe(func() error { return c.read(fetchCtx) }))
	if c.cfg.ClaimIdle > 0 {
		g.Go(app.Safe(func() error { return c.claimLoop(fetchCtx) }))
	}
	c.log.Info(ctx, "consumer started", "consumer", c.name, "stream", c.cfg.Stream,
		"group", c.cfg.Group, "member", c.cfg.Consumer)
	ready()
	return g.Wait() //nolint:wrapcheck // panics recovered by app.Safe
}

// Stop stops reading, waits for the handlers in flight within the
// deadline of ctx and leaves the client open: redb closes it.
func (c *Consumer) Stop(ctx context.Context) error {
	if c.backlog != nil {
		_ = c.backlog.Unregister() // fails only for a callback already removed
	}
	c.mu.Lock()
	select {
	case <-c.stopping:
	default:
		close(c.stopping)
	}
	started := c.started
	c.mu.Unlock()
	if !started {
		return nil
	}
	select { // the read in progress ends within Block
	case <-c.fetching:
	case <-ctx.Done():
	}
	if err := c.disp.Stop(ctx); err != nil {
		return fmt.Errorf("redisstream %s: %w", c.name, err)
	}
	return nil
}

// Check reports the last read or claim error, until one succeeds again.
func (c *Consumer) Check(context.Context) error {
	if err := c.lastErr.Load(); err != nil {
		return *err
	}
	return nil
}

func (c *Consumer) setErr(err error) {
	if err == nil {
		c.lastErr.Store(nil)
		return
	}
	c.lastErr.Store(&err)
}

// read reads new entries until ctx ends.
func (c *Consumer) read(ctx context.Context) error {
	for ctx.Err() == nil {
		streams, err := c.client.XReadGroup(ctx, &redis.XReadGroupArgs{
			Group:    c.cfg.Group,
			Consumer: c.cfg.Consumer,
			Streams:  []string{c.cfg.Stream, ">"},
			Count:    c.cfg.Batch,
			Block:    c.cfg.Block,
		}).Result()
		if errors.Is(err, redis.Nil) {
			c.setErr(nil)
			continue
		}
		if err != nil {
			if ctx.Err() != nil {
				return nil //nolint:nilerr // stopping
			}
			c.fail(ctx, "read", err)
			continue
		}
		c.setErr(nil)
		for _, s := range streams {
			for _, x := range s.Messages {
				if err := c.disp.Submit(ctx, decode(s.Stream, x, 1)); err != nil {
					return nil //nolint:nilerr // stopping: the entry stays pending and is claimed later
				}
			}
		}
	}
	return nil
}

// claimLoop claims the entries pending for longer than ClaimIdle, at once
// and then every ClaimIdle/2.
func (c *Consumer) claimLoop(ctx context.Context) error {
	ticker := time.NewTicker(max(c.cfg.ClaimIdle/2, 10*time.Millisecond))
	defer ticker.Stop()
	for {
		for {
			n, err := c.claim(ctx)
			if err != nil {
				if ctx.Err() != nil {
					return nil
				}
				c.fail(ctx, "claim", err)
				break
			}
			if n < c.cfg.Batch { // no more idle entries
				break
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// claim claims one batch of idle entries and returns how many were
// pending.
func (c *Consumer) claim(ctx context.Context) (int64, error) {
	pending, err := c.client.XPendingExt(ctx, &redis.XPendingExtArgs{
		Stream: c.cfg.Stream, Group: c.cfg.Group, Idle: c.cfg.ClaimIdle,
		Start: "-", End: "+", Count: c.cfg.Batch,
	}).Result()
	if err != nil || len(pending) == 0 {
		return 0, err //nolint:wrapcheck // wrapped by fail
	}
	deliveries := make(map[string]int64, len(pending))
	ids := make([]string, len(pending))
	for i, p := range pending {
		ids[i] = p.ID
		deliveries[p.ID] = p.RetryCount + 1 // XCLAIM counts one more
	}
	claimed, err := c.client.XClaim(ctx, &redis.XClaimArgs{
		Stream: c.cfg.Stream, Group: c.cfg.Group, Consumer: c.cfg.Consumer,
		MinIdle: c.cfg.ClaimIdle, Messages: ids,
	}).Result()
	if err != nil {
		return 0, err //nolint:wrapcheck // wrapped by fail
	}
	c.setErr(nil)
	for _, x := range claimed {
		msg := decode(c.cfg.Stream, x, int(deliveries[x.ID]))
		if deliveries[x.ID] > c.cfg.MaxDeliveries {
			c.poison(ctx, msg)
			continue
		}
		c.log.Info(ctx, "claimed pending message", "consumer", c.name, "message_id", msg.ID, "delivery", msg.Delivery)
		if err := c.disp.Submit(ctx, msg); err != nil {
			return 0, nil //nolint:nilerr // stopping: the entry stays pending
		}
	}
	return int64(len(pending)), nil
}

// poison dead-letters an entry delivered too often, without the handler.
func (c *Consumer) poison(ctx context.Context, msg *messaging.Message) {
	err := fmt.Errorf("delivered %d times, more than max_deliveries %d", msg.Delivery, c.cfg.MaxDeliveries)
	outcome := messaging.Drop
	if c.cfg.DeadLetter != "" {
		outcome = messaging.DeadLetter
	}
	c.log.Error(ctx, "message delivered too often, not handled", "consumer", c.name,
		"message_id", msg.ID, "outcome", outcome.String(), "err", err)
	c.settle(ctx, msg, outcome, err)
}

func (c *Consumer) fail(ctx context.Context, op string, err error) {
	err = fmt.Errorf("redisstream %s: %s %s: %w", c.name, op, c.cfg.Stream, err)
	c.setErr(err)
	c.log.Warn(ctx, "consumer "+op+" failed", "consumer", c.name, "err", err)
	select {
	case <-ctx.Done():
	case <-time.After(retryWait):
	}
}

// settle acknowledges msg, dead-letters it in the same transaction, or
// leaves it pending (Abandon).
func (c *Consumer) settle(ctx context.Context, msg *messaging.Message, outcome messaging.Outcome, cause error) {
	var err error
	switch outcome {
	case messaging.Ack, messaging.Drop:
		err = c.client.XAck(ctx, c.cfg.Stream, c.cfg.Group, msg.ID).Err()
	case messaging.DeadLetter:
		dl := c.proc.DeadLetterMessage(msg, cause)
		_, err = c.client.TxPipelined(ctx, func(p redis.Pipeliner) error {
			p.XAdd(ctx, &redis.XAddArgs{Stream: dl.Topic, Values: encode(dl)})
			p.XAck(ctx, c.cfg.Stream, c.cfg.Group, msg.ID)
			return nil
		})
	case messaging.Abandon:
		return
	}
	if err != nil {
		c.log.Error(ctx, "settling message failed: it stays pending and is claimed again",
			"consumer", c.name, "message_id", msg.ID, "outcome", outcome.String(), "err", err)
	}
}
