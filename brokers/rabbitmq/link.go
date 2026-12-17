package rabbitmq

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"sync"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// Pauses between two attempts to reconnect.
const (
	minReconnectWait = 500 * time.Millisecond
	maxReconnectWait = 15 * time.Second
)

// link is a connection that is opened again when it is lost.
type link struct {
	module string
	role   string // "publish" or "consume", for the logs
	cfg    *Config

	mu   sync.Mutex
	conn *amqp.Connection
	done chan struct{} // closed when keep returns; nil before it runs
}

// open connects to the first node that answers.
func (l *link) open(ctx context.Context) error {
	var errs []error
	for _, url := range l.cfg.URLs {
		conn, err := l.dial(ctx, url)
		if err == nil {
			l.mu.Lock()
			l.conn = conn
			l.mu.Unlock()
			return nil
		}
		errs = append(errs, err)
		if ctx.Err() != nil {
			break
		}
	}
	return fmt.Errorf("connect: %w", errors.Join(errs...))
}

func (l *link) dial(ctx context.Context, url string) (*amqp.Connection, error) {
	props := amqp.NewConnectionProperties()
	props.SetClientConnectionName(l.module + " " + l.role)
	cut := func() bool { return true }
	conn, err := amqp.DialConfig(url, amqp.Config{
		SASL:       []amqp.Authentication{&amqp.PlainAuth{Username: l.cfg.Username, Password: l.cfg.Password.Reveal()}},
		Vhost:      l.cfg.VHost,
		Heartbeat:  l.cfg.Heartbeat,
		Properties: props,
		Dial: func(network, addr string) (net.Conn, error) {
			d := net.Dialer{Timeout: l.cfg.ConnectTimeout}
			nc, err := d.DialContext(ctx, network, addr)
			if err != nil {
				return nil, err //nolint:wrapcheck // wrapped by open
			}
			// The handshake takes no context: closing the connection ends it.
			cut = context.AfterFunc(ctx, func() { _ = nc.Close() })
			// The client clears the deadline after the handshake.
			return nc, nc.SetDeadline(time.Now().Add(l.cfg.ConnectTimeout)) //nolint:wrapcheck // wrapped by open
		},
	})
	if err != nil {
		cut()
		return nil, err //nolint:wrapcheck // wrapped by open
	}
	if !cut() { // ctx ended, the connection is closed
		return nil, ctx.Err() //nolint:wrapcheck // wrapped by open
	}
	return conn, nil
}

// current returns the connection, or ErrNotConnected while it is lost.
func (l *link) current() (*amqp.Connection, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.conn == nil || l.conn.IsClosed() {
		return nil, ErrNotConnected
	}
	return l.conn, nil
}

// start runs keep until ctx ends.
func (l *link) start(ctx context.Context) {
	l.done = make(chan struct{})
	go func() {
		defer close(l.done)
		if err := app.Safe(func() error { l.keep(ctx); return nil })(); err != nil {
			logger.Error(ctx, "rabbitmq reconnecting failed for good", "module", l.module, "role", l.role, "err", err)
		}
	}()
}

// keep opens the connection again each time it is lost, until ctx ends.
func (l *link) keep(ctx context.Context) {
	for {
		l.mu.Lock()
		conn := l.conn
		l.mu.Unlock()
		err := l.watch(ctx, conn)
		if ctx.Err() != nil {
			return
		}
		logger.Warn(ctx, "rabbitmq connection lost, reconnecting", "module", l.module, "role", l.role, "err", err)
		for wait := minReconnectWait; ; wait = min(2*wait, maxReconnectWait) {
			pause(ctx, wait/2+rand.N(wait/2)) //nolint:gosec // jitter
			err := l.open(ctx)
			if err == nil {
				break
			}
			if ctx.Err() != nil {
				return
			}
			logger.Warn(ctx, "rabbitmq reconnect failed", "module", l.module, "role", l.role, "err", err)
		}
		logger.Info(ctx, "rabbitmq reconnected", "module", l.module, "role", l.role)
	}
}

// watch waits until conn is lost, and returns why, or ctx ends. It logs when
// the broker blocks the connection because it is short of memory or disk:
// Publish then times out.
func (l *link) watch(ctx context.Context, conn *amqp.Connection) error {
	closed := conn.NotifyClose(make(chan *amqp.Error, 1))
	blocked := conn.NotifyBlocked(make(chan amqp.Blocking, 1))
	for {
		select {
		case <-ctx.Done():
			return nil
		case b, ok := <-blocked:
			if !ok {
				blocked = nil // closed says why
				continue
			}
			logger.Warn(ctx, "rabbitmq connection blocked or unblocked by the broker", "module", l.module,
				"role", l.role, "blocked", b.Active, "reason", b.Reason)
		case err, ok := <-closed:
			if !ok || err == nil {
				return amqp.ErrClosed
			}
			return err
		}
	}
}

// close waits for keep, whose context has ended, then closes the connection
// within timeout. The broker gives the messages that were not acknowledged
// to another consumer.
func (l *link) close(timeout time.Duration) error {
	if l.done != nil {
		<-l.done
	}
	conn, err := l.current()
	if err != nil {
		return nil //nolint:nilerr // already closed
	}
	err = conn.CloseDeadline(time.Now().Add(timeout))
	if err != nil && !errors.Is(err, amqp.ErrClosed) {
		return fmt.Errorf("disconnect: %w", err)
	}
	return nil
}

// within runs fn, a call of the client that takes no context, and gives up
// on it when ctx ends. fn then goes on until the broker answers or the
// connection is closed.
func within(ctx context.Context, fn func() error) error {
	result := make(chan error, 1)
	go func() { result <- app.Safe(fn)() }()
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		return fmt.Errorf("no answer from the broker: %w", context.Cause(ctx))
	}
}

// pause waits for d or the end of ctx.
func pause(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}
