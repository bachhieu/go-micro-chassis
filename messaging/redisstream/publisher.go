package redisstream

import (
	"context"
	"errors"
	"fmt"

	"github.com/redis/go-redis/v9"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/bachhieu/go-micro-chassis/messaging"
)

const system = "redis"

// Publisher adds messages to streams with XADD. It is safe for concurrent
// use.
type Publisher struct {
	client redis.UniversalClient
	maxLen int64
	tp     trace.TracerProvider
	prop   propagation.TextMapPropagator
}

var _ messaging.Publisher = (*Publisher)(nil)

// PublisherOption configures a Publisher.
type PublisherOption func(*Publisher)

// WithMaxLen trims each stream to about n entries on every publish (XADD
// MAXLEN ~ n); 0, the default, never trims. Trimmed entries are gone even
// if a group has not read them yet.
func WithMaxLen(n int64) PublisherOption {
	return func(p *Publisher) { p.maxLen = n }
}

// WithPublisherTracing sets the tracer provider and propagator; the
// defaults are the global ones.
func WithPublisherTracing(tp trace.TracerProvider, prop propagation.TextMapPropagator) PublisherOption {
	return func(p *Publisher) { p.tp, p.prop = tp, prop }
}

// NewPublisher returns a publisher on client, such as
// redb.GetClient("events").
func NewPublisher(client redis.UniversalClient, opts ...PublisherOption) (*Publisher, error) {
	if client == nil {
		return nil, errors.New("redisstream: nil client")
	}
	p := &Publisher{client: client}
	for _, opt := range opts {
		opt(p)
	}
	return p, nil
}

// Publish adds msg to the stream msg.Topic and sets msg.ID to the entry
// ID. An ID msg already had is kept in its "message-id" header.
func (p *Publisher) Publish(ctx context.Context, msg *messaging.Message) error {
	if msg.Topic == "" {
		return errors.New("redisstream: publish: empty topic")
	}
	ctx, end := messaging.StartPublish(ctx, system, msg, p.tp, p.prop)
	id, err := p.client.XAdd(ctx, &redis.XAddArgs{
		Stream: msg.Topic,
		MaxLen: p.maxLen,
		Approx: p.maxLen > 0,
		Values: encode(msg),
	}).Result()
	if err == nil {
		msg.ID = id
	} else {
		err = fmt.Errorf("redisstream: publish to %s: %w", msg.Topic, err)
	}
	end(err)
	return err
}
