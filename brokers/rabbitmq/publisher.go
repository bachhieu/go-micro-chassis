package rabbitmq

import (
	"context"
	"errors"
	"fmt"
	"sync"

	amqp "github.com/rabbitmq/amqp091-go"
)

// publisher publishes on one channel in confirm mode, opened again when the
// connection or the channel was lost.
type publisher struct {
	link *link

	mu  sync.Mutex
	cur *confirmChannel
}

// confirmChannel matches the messages the broker returned, because no queue
// takes them, to the Publish calls that wait. The broker sends the return of
// a message before its confirmation.
type confirmChannel struct {
	ch      *amqp.Channel
	settled chan struct{} // received from once the returns so far are kept
	done    chan struct{} // closed when the channel is
	err     error         // why it closed, set before done is closed

	mu      sync.Mutex
	waiting map[returnKey]*waiter
}

type returnKey struct{ routingKey, id string }

// waiter is shared by the calls that publish the same message at once.
type waiter struct {
	calls  int
	reason string // why the message was returned, or ""
}

// channel returns the open channel, or opens one.
func (p *publisher) channel() (*confirmChannel, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cur != nil && !p.cur.ch.IsClosed() {
		return p.cur, nil
	}
	conn, err := p.link.current()
	if err != nil {
		return nil, err
	}
	ch, err := conn.Channel()
	if err != nil {
		return nil, fmt.Errorf("open channel: %w", err)
	}
	if err := ch.Confirm(false); err != nil {
		_ = ch.Close()
		return nil, fmt.Errorf("confirm mode: %w", err)
	}
	c := &confirmChannel{
		ch: ch, settled: make(chan struct{}), done: make(chan struct{}), waiting: map[returnKey]*waiter{},
	}
	closed := ch.NotifyClose(make(chan *amqp.Error, 1))
	// Unbuffered: the client reads the confirmation of a message only once
	// collect has its return.
	go c.collect(ch.NotifyReturn(make(chan amqp.Return)), closed)
	p.cur = c
	return c, nil
}

// collect keeps the returned messages until the channel is closed.
func (c *confirmChannel) collect(returns <-chan amqp.Return, closed <-chan *amqp.Error) {
	for {
		select {
		case r, ok := <-returns:
			if !ok {
				c.err = amqp.ErrClosed
				if err := <-closed; err != nil {
					c.err = err
				}
				close(c.done)
				return
			}
			c.mu.Lock()
			if w := c.waiting[returnKey{r.RoutingKey, r.MessageId}]; w != nil {
				w.reason = r.ReplyText
			}
			c.mu.Unlock()
		case c.settled <- struct{}{}:
		}
	}
}

func (c *confirmChannel) wait(key returnKey) *waiter {
	c.mu.Lock()
	defer c.mu.Unlock()
	w := c.waiting[key]
	if w == nil {
		w = &waiter{}
		c.waiting[key] = w
	}
	w.calls++
	return w
}

func (c *confirmChannel) forget(key returnKey, w *waiter) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if w.calls--; w.calls == 0 {
		delete(c.waiting, key)
	}
}

// publish sends msg and waits until the broker confirmed it, or ctx ends.
func (p *publisher) publish(ctx context.Context, exchange, routingKey string, mandatory bool, msg amqp.Publishing) error {
	return within(ctx, func() error {
		c, err := p.channel()
		if err != nil {
			return err
		}
		key := returnKey{routingKey, msg.MessageId}
		w := c.wait(key)
		defer c.forget(key, w)
		confirm, err := c.ch.PublishWithDeferredConfirm(exchange, routingKey, mandatory, false, msg)
		if err != nil {
			return err //nolint:wrapcheck // wrapped by Publish
		}
		acked, err := confirm.WaitContext(ctx)
		if err != nil {
			return fmt.Errorf("not confirmed: %w", err)
		}
		if !acked {
			if c.ch.IsClosed() {
				<-c.done
				return fmt.Errorf("not confirmed: %w", c.err)
			}
			return errors.New("refused by the broker")
		}
		select {
		case <-c.settled:
		case <-c.done:
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if w.reason != "" {
			return fmt.Errorf("%w: %s", ErrUnroutable, w.reason)
		}
		return nil
	})
}
