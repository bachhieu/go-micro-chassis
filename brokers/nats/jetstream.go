package nats

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/nats-io/nats.go/jetstream"
	"golang.org/x/sync/errgroup"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/brokers"
	"github.com/bachhieu/go-micro-chassis/logger"
)

const (
	// nextTimeout ends the wait for a message; one that ends without an
	// error shows that the consumer works again.
	nextTimeout = 5 * time.Second
	// drainTimeout bounds the wait for the messages the server had already
	// sent when reading stops; it only runs out without a working server.
	drainTimeout = time.Second
	// retryWait is the pause after a failed read, and before a message whose
	// dead letter failed is delivered again.
	retryWait = time.Second
)

// pendingMsg is a JetStream message to acknowledge.
type pendingMsg struct{ jetstream.Msg }

func (c *Client) initJetStream(ctx context.Context) error {
	js, err := jetstream.New(c.conn)
	if err != nil {
		return fmt.Errorf("jetstream: %w", err)
	}
	c.js = js
	ctx, cancel := context.WithTimeout(ctx, c.cfg.ConnectTimeout)
	defer cancel()
	if len(c.subs) == 0 {
		if _, err := js.AccountInfo(ctx); err != nil {
			return fmt.Errorf("jetstream: %w", err)
		}
		return nil
	}
	if err := c.ensureStream(ctx); err != nil {
		return err
	}
	for _, s := range c.subs {
		consumer, err := c.ensureConsumer(ctx, s)
		if err != nil {
			return err
		}
		if s.backlog, err = s.proc.RegisterBacklog(queryBacklog(s.subject, consumer)); err != nil {
			return err
		}
	}
	return nil
}

// ensureStream checks that the stream holds the subjects of the client, or
// creates it with Declare when it is missing.
func (c *Client) ensureStream(ctx context.Context) error {
	subjects := make([]string, 0, len(c.subs)+1)
	for _, s := range c.subs {
		subjects = append(subjects, s.subject)
	}
	stream, err := c.js.Stream(ctx, c.cfg.Stream)
	if errors.Is(err, jetstream.ErrStreamNotFound) {
		if !c.cfg.Declare {
			return fmt.Errorf("stream %s does not exist: create it or set declare", c.cfg.Stream)
		}
		if c.cfg.DeadLetter != "" {
			subjects = append(subjects, c.cfg.DeadLetter)
		}
		_, err := c.js.CreateStream(ctx, jetstream.StreamConfig{Name: c.cfg.Stream, Subjects: streamSubjects(subjects)})
		if err != nil && !errors.Is(err, jetstream.ErrStreamNameAlreadyInUse) { // by another replica
			return fmt.Errorf("create stream %s: %w", c.cfg.Stream, err)
		}
		logger.Info(ctx, "nats stream created", "module", c.name, "stream", c.cfg.Stream)
		return nil
	}
	if err != nil {
		return fmt.Errorf("stream %s: %w", c.cfg.Stream, err)
	}
	for _, subject := range subjects {
		held := false
		for _, has := range stream.CachedInfo().Config.Subjects {
			held = held || covers(has, subject) || covers(subject, has)
		}
		if !held {
			return fmt.Errorf("stream %s does not hold the subject %s", c.cfg.Stream, subject)
		}
	}
	if c.cfg.DeadLetter != "" {
		if _, err := c.js.StreamNameBySubject(ctx, c.cfg.DeadLetter); err != nil {
			return fmt.Errorf("no stream for dead_letter %s: %w", c.cfg.DeadLetter, err)
		}
	}
	return nil
}

// ensureConsumer returns the durable consumer of s, creating it when it is
// missing. Where a consumer started cannot be changed, so one that exists
// keeps its start, and any other setting than AckWait.
func (c *Client) ensureConsumer(ctx context.Context, s *subscription) (jetstream.Consumer, error) {
	name := consumerName(c.cfg.Group, s.subject)
	cfg := jetstream.ConsumerConfig{
		Durable:       name,
		FilterSubject: s.subject,
		AckPolicy:     jetstream.AckExplicitPolicy,
		AckWait:       c.cfg.AckWait,
		DeliverPolicy: jetstream.DeliverAllPolicy,
	}
	if c.cfg.Start == StartLatest {
		cfg.DeliverPolicy = jetstream.DeliverNewPolicy
	}
	old, err := c.js.Consumer(ctx, c.cfg.Stream, name)
	switch {
	case err == nil:
		if old.CachedInfo().Config.AckWait == c.cfg.AckWait {
			return old, nil
		}
		cfg = old.CachedInfo().Config
		cfg.AckWait = c.cfg.AckWait
	case !errors.Is(err, jetstream.ErrConsumerNotFound):
		return nil, fmt.Errorf("consumer %s: %w", name, err)
	}
	consumer, err := c.js.CreateOrUpdateConsumer(ctx, c.cfg.Stream, cfg)
	if err != nil {
		return nil, fmt.Errorf("create consumer %s: %w", name, err)
	}
	return consumer, nil
}

func queryBacklog(subject string, consumer jetstream.Consumer) func(context.Context) (brokers.Backlog, error) {
	return func(ctx context.Context) (brokers.Backlog, error) {
		info, err := consumer.Info(ctx)
		if err != nil {
			return brokers.Backlog{}, fmt.Errorf("consumer info: %w", err)
		}
		return brokers.Backlog{
			Destination: subject,
			Lag:         int64(info.NumPending), LagKnown: true, //nolint:gosec // a number of messages
			Pending: int64(info.NumAckPending), PendingKnown: true,
		}, nil
	}
}

// runJetStream reads every subscription until readCtx ends, then waits until
// the messages in flight are settled, or ctx ends.
func (c *Client) runJetStream(ctx, readCtx context.Context, ready func()) error {
	readers, g := new(errgroup.Group), new(errgroup.Group)
	for _, s := range c.subs {
		readers.Go(app.Safe(func() error { c.read(readCtx, s); return nil }))
	}
	g.Go(app.Safe(func() error { c.extendAckWait(ctx); return nil }))
	logger.Info(ctx, "consumer started", "module", c.name, "stream", c.cfg.Stream,
		"group", c.cfg.Group, "subjects", len(c.subs))
	ready()
	err := readers.Wait()
	close(c.readDone)
	if err != nil { // a panic: the app stops, so nobody waits for the rest
		return err //nolint:wrapcheck // recovered by app.Safe
	}
	return g.Wait() //nolint:wrapcheck // panics recovered by app.Safe
}

// read reads the durable consumer of s until ctx ends. It opens it again
// after an error, such as a consumer that was deleted.
func (c *Client) read(ctx context.Context, s *subscription) {
	for ctx.Err() == nil {
		err := c.readOnce(ctx, s)
		if ctx.Err() != nil {
			return
		}
		c.readFailed(ctx, s, err)
		select {
		case <-ctx.Done():
		case <-time.After(retryWait):
		}
	}
}

func (c *Client) readOnce(ctx context.Context, s *subscription) error {
	openCtx, cancel := context.WithTimeout(ctx, c.cfg.ConnectTimeout)
	defer cancel()
	consumer, err := c.ensureConsumer(openCtx, s)
	if err != nil {
		return err
	}
	// No more messages wait here than there are handlers: the others can go
	// to another replica.
	messages, err := consumer.Messages(jetstream.PullMaxMessages(c.cfg.Concurrency))
	if err != nil {
		return fmt.Errorf("read: %w", err)
	}
	defer messages.Stop()
	nextCtx, stopNext := context.WithCancel(context.WithoutCancel(ctx))
	defer stopNext()
	defer context.AfterFunc(ctx, func() {
		messages.Drain() // Next returns what was received, then an error
		time.AfterFunc(drainTimeout, stopNext)
	})()
	for {
		m, err := next(nextCtx, messages)
		switch {
		case err == nil:
			s.lastErr.Store(nil)
			c.receive(ctx, s, m)
		case errors.Is(err, context.DeadlineExceeded): // nothing to read
			s.lastErr.Store(nil)
		case errors.Is(err, jetstream.ErrNoHeartbeat): // the next call asks again
			c.readFailed(ctx, s, err)
		default:
			return fmt.Errorf("read: %w", err)
		}
	}
}

// next waits for the next message, for nextTimeout at most.
func next(ctx context.Context, messages jetstream.MessagesContext) (jetstream.Msg, error) {
	ctx, cancel := context.WithTimeout(ctx, nextTimeout)
	defer cancel()
	return messages.Next(jetstream.NextContext(ctx)) //nolint:wrapcheck // wrapped by readOnce
}

func (c *Client) readFailed(ctx context.Context, s *subscription, err error) {
	err = fmt.Errorf("nats %s: %s: %w", c.name, s.subject, err)
	s.lastErr.Store(&err)
	logger.Warn(ctx, "consumer read failed", "module", c.name, "err", err)
}

// receive hands m to a handler of s, or gives it back when stopping.
func (c *Client) receive(ctx context.Context, s *subscription, m jetstream.Msg) {
	msg := fromMsg(m.Subject(), m.Data(), m.Headers())
	if meta, err := m.Metadata(); err == nil {
		msg.Delivery = int(meta.NumDelivered) //nolint:gosec // a small count
		if msg.ID == "" {
			msg.ID = fmt.Sprintf("%s-%d", meta.Stream, meta.Sequence.Stream)
		}
	}
	c.pending.Store(msg, &pendingMsg{m})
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

// extendAckWait tells the server that the messages in flight are still being
// handled, until they are settled: a handler and its retries may take longer
// than AckWait.
func (c *Client) extendAckWait(ctx context.Context) {
	ticker := time.NewTicker(c.cfg.AckWait / 3)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.settled.Done():
			return
		case <-ticker.C:
		}
		c.pending.Range(func(_, v any) bool {
			m, _ := v.(*pendingMsg) //nolint:errcheck // always a *pendingMsg
			_ = m.InProgress()      // fails once acknowledged, or while disconnected
			return true
		})
	}
}
