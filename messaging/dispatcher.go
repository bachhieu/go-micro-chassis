package messaging

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// ErrDispatcherClosed means Submit was called after Stop began.
var ErrDispatcherClosed = errors.New("messaging: dispatcher closed")

// settleTimeout bounds one Settle call, which acknowledges or
// dead-letters a message even when the consumer is stopping.
const settleTimeout = 10 * time.Second

// Settle acknowledges, dead-letters or abandons msg after the Processor
// decided its outcome. Adapters implement it with the broker's ack. Its
// ctx is not cancelled by Stop, only bounded in time.
type Settle func(ctx context.Context, msg *Message, outcome Outcome, err error)

// Dispatcher runs the Processor on the messages an adapter fetches, on
// ConsumerConfig.Concurrency goroutines, and settles each one. It gives
// every adapter the same shutdown: Stop closes the intake, waits for the
// messages in flight within its deadline, then cancels them.
type Dispatcher struct {
	proc   *Processor
	settle Settle

	queue     chan *Message // unbuffered: a message is taken only by a free handler
	closing   chan struct{} // closed when Stop begins
	closeOnce sync.Once
	base      context.Context // cancelled to abort the handlers
	cancel    context.CancelFunc
	wg        sync.WaitGroup
}

// NewDispatcher returns a dispatcher that settles messages with settle.
func NewDispatcher(p *Processor, settle Settle) *Dispatcher {
	return &Dispatcher{proc: p, settle: settle, queue: make(chan *Message), closing: make(chan struct{})}
}

// Start starts the handler goroutines. The handlers get the values of ctx;
// they are cancelled when ctx ends (a hard abort of the module) or when
// Stop's deadline passes.
func (d *Dispatcher) Start(ctx context.Context) {
	d.base, d.cancel = context.WithCancel(context.WithoutCancel(ctx))
	context.AfterFunc(ctx, d.cancel)
	for range d.proc.cfg.Concurrency {
		d.wg.Go(d.work)
	}
}

func (d *Dispatcher) work() {
	for {
		var msg *Message
		select {
		case msg = <-d.queue:
		case <-d.closing:
			return
		}
		outcome, err := d.proc.Process(d.base, msg)
		ctx, cancel := context.WithTimeout(context.WithoutCancel(d.base), settleTimeout)
		d.settle(ctx, msg, outcome, err)
		cancel()
	}
}

// Submit hands msg to a free handler goroutine, waiting for one. It
// returns ctx's error if ctx ends first, and ErrDispatcherClosed once Stop
// began; the message is then not processed and must not be acknowledged.
func (d *Dispatcher) Submit(ctx context.Context, msg *Message) error {
	select {
	case <-d.closing:
		return ErrDispatcherClosed
	default:
	}
	select {
	case d.queue <- msg:
		return nil
	case <-d.closing:
		return ErrDispatcherClosed
	case <-ctx.Done():
		return fmt.Errorf("messaging: submit: %w", context.Cause(ctx))
	}
}

// Stop stops taking messages and waits for those in flight. If ctx ends
// first, it cancels their handlers, waits for them to return, and returns
// an error: their messages were abandoned, so the broker delivers them
// again. The adapter must stop calling Submit before it calls Stop.
func (d *Dispatcher) Stop(ctx context.Context) error {
	d.closeOnce.Do(func() { close(d.closing) })
	if d.base == nil { // never started
		return nil
	}
	done := make(chan struct{})
	go func() {
		d.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		d.cancel()
		return nil
	case <-ctx.Done():
		d.cancel()
		<-done
		return fmt.Errorf("messaging: handlers cancelled at the shutdown deadline: %w", context.Cause(ctx))
	}
}
