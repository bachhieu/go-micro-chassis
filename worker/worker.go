// Package worker runs background tasks on a bounded pool of goroutines, as
// an app module: Init reads its config, Start runs the workers, Stop drains
// the queue within the shutdown deadline.
//
//	pool := worker.New("emails")
//	_ = a.Register(db, pool, httpServer)
//	// in a handler:
//	err := pool.Submit(ctx, func(ctx context.Context) error {
//		return mailer.Send(ctx, msg)
//	})
//
// A task gets the values of the context it was submitted with (request ID,
// trace, ...) but not its cancellation: it is cancelled when its timeout
// passes or the pool stops for good. A task that fails or panics is logged
// and passed to the error handler; the pool keeps running and never
// retries it.
package worker

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/metric"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/app/apperr"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// Task is a unit of background work.
type Task func(ctx context.Context) error

// Errors returned by Submit, TrySubmit and Stop.
var (
	// ErrNotInitialized means a task was submitted before Init.
	ErrNotInitialized = errors.New("worker: pool not initialized")
	// ErrClosed means a task was submitted after Stop began.
	ErrClosed = errors.New("worker: pool closed")
	// ErrQueueFull means TrySubmit found no room in the queue.
	ErrQueueFull = errors.New("worker: queue full")
	// ErrTasksDropped means Stop dropped queued tasks.
	ErrTasksDropped = errors.New("worker: queued tasks dropped")
)

type job struct {
	ctx  context.Context // values of the submitter, no cancellation
	task Task
}

// Pool is a bounded pool of workers. It implements app.Module.
type Pool struct {
	name    string
	cfg     Config
	cfgSet  bool
	log     logger.Logger
	onError func(context.Context, error)

	mu      sync.RWMutex // write-locked to close queue
	queue   chan job
	closing chan struct{} // closed when Stop begins
	closed  bool

	base    context.Context // cancelled when the pool stops for good
	cancel  context.CancelFunc
	wg      sync.WaitGroup // running workers
	discard atomic.Bool    // workers drop the queued tasks
	dropped atomic.Int64   // tasks dropped by workers

	meterProvider metric.MeterProvider // nil: the global provider
	metrics       *poolMetrics
	metricsDone   sync.Once
}

var _ app.Module = (*Pool)(nil)

// Option configures a Pool.
type Option func(*Pool)

// WithConfig sets the config and skips the config section.
func WithConfig(c Config) Option {
	return func(p *Pool) { p.cfg, p.cfgSet = c, true }
}

// WithLogger sets the logger for failed tasks. The default is
// logger.Default().
func WithLogger(l logger.Logger) Option {
	return func(p *Pool) {
		if l != nil {
			p.log = l
		}
	}
}

// WithErrorHandler calls fn with every task error and recovered panic (an
// *apperr.Error with CodePanic and the stack), e.g. for metrics or alerts.
func WithErrorHandler(fn func(ctx context.Context, err error)) Option {
	return func(p *Pool) { p.onError = fn }
}

// New returns a pool named name; its config section is workers.<name>.
func New(name string, opts ...Option) *Pool {
	p := &Pool{name: name, cfg: DefaultConfig(), log: logger.Default(), closing: make(chan struct{})}
	for _, opt := range opts {
		opt(p)
	}
	return p
}

// Name returns the pool name.
func (p *Pool) Name() string { return p.name }

// Category returns "worker".
func (*Pool) Category() string { return "worker" }

// Validate does nothing: Init reads and validates the config.
func (*Pool) Validate(context.Context) error { return nil }

// Check returns nil: it has no health check of its own.
func (*Pool) Check(context.Context) error { return nil }

// Init reads the config section workers.<name>, unless WithConfig was
// given, and creates the queue: tasks can be submitted from now on and
// run once Start runs.
func (p *Pool) Init(context.Context) error {
	cfg := p.cfg
	if !p.cfgSet {
		if err := config.UnmarshalKey(Section+"."+p.name, &cfg); err != nil && !errors.Is(err, config.ErrNotInitialized) {
			return fmt.Errorf("worker %s: %w", p.name, err)
		}
	}
	if cfg.Size < 1 || cfg.QueueSize < 0 || cfg.TaskTimeout < 0 {
		return fmt.Errorf("worker %s: invalid config %+v", p.name, cfg)
	}
	m, err := p.newMetrics()
	if err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cfg = cfg
	p.queue = make(chan job, cfg.QueueSize)
	p.metrics = m
	return nil
}

// Start runs the workers, calls ready and blocks until they have all
// returned after Stop, or until ctx ends.
func (p *Pool) Start(ctx context.Context, ready func()) error {
	p.base, p.cancel = context.WithCancel(context.WithoutCancel(ctx))
	for range p.cfg.Size {
		p.wg.Go(p.work)
	}
	ready()
	select {
	case <-p.workersDone():
		return nil
	case <-ctx.Done():
		return fmt.Errorf("worker %s: %w", p.name, ctx.Err())
	}
}

// workersDone returns a channel closed once every worker has returned.
func (p *Pool) workersDone() <-chan struct{} {
	done := make(chan struct{})
	go func() { p.wg.Wait(); close(done) }()
	return done
}

// Stop stops taking tasks and waits for the workers: with Drain, until the
// queue is empty, else until the running tasks end. When ctx ends first, it
// cancels the running tasks, drops the queued ones and returns an error
// that wraps ErrTasksDropped with their number.
func (p *Pool) Stop(ctx context.Context) error {
	select {
	case <-p.closing:
	default:
		close(p.closing)
	}
	p.mu.Lock()
	if !p.closed && p.queue != nil {
		p.closed = true
		close(p.queue)
	}
	p.mu.Unlock()

	if p.queue == nil {
		return nil // never initialized
	}
	if p.base == nil { // never started: nothing ran the queue
		for range p.queue {
			p.dropped.Add(1)
		}
		return p.droppedErr(ctx)
	}
	if !p.cfg.Drain {
		p.discard.Store(true)
	}

	done := p.workersDone()
	select {
	case <-done:
	case <-ctx.Done():
		p.discard.Store(true)
		p.cancel()
		<-done // running tasks see their context cancelled
	}
	p.cancel()
	return p.droppedErr(ctx)
}

// droppedErr reports the dropped tasks, in the error and the metrics, and
// ends the metrics of the pool.
func (p *Pool) droppedErr(ctx context.Context) error {
	n := p.dropped.Load()
	p.metricsDone.Do(func() {
		if n > 0 {
			p.metrics.dropped(ctx, n)
		}
		p.metrics.unregister()
	})
	if n > 0 {
		return fmt.Errorf("worker %s: %w: %d", p.name, ErrTasksDropped, n)
	}
	return nil
}

// Submit queues task, waiting while the queue is full. It returns an error
// when ctx ends first, after Stop began (ErrClosed) or before Init
// (ErrNotInitialized). The task keeps the values of ctx, not its
// cancellation.
func (p *Pool) Submit(ctx context.Context, task Task) error {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if err := p.check(); err != nil {
		return err
	}
	select {
	case p.queue <- job{context.WithoutCancel(ctx), task}:
		return nil
	case <-p.closing:
		return ErrClosed
	case <-ctx.Done():
		return fmt.Errorf("worker %s: submit: %w", p.name, ctx.Err())
	}
}

// TrySubmit queues task if there is room, else returns ErrQueueFull. The
// task runs with context.Background values.
func (p *Pool) TrySubmit(task Task) error {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if err := p.check(); err != nil {
		return err
	}
	select {
	case p.queue <- job{context.Background(), task}:
		return nil
	default:
		return ErrQueueFull
	}
}

func (p *Pool) check() error {
	switch {
	case p.queue == nil:
		return ErrNotInitialized
	case p.closed:
		return ErrClosed
	}
	return nil
}

func (p *Pool) work() {
	for j := range p.queue {
		if p.discard.Load() {
			p.dropped.Add(1)
			continue
		}
		p.run(j)
	}
}

// run runs one task with the timeout and recovers a panic.
func (p *Pool) run(j job) {
	ctx, cancel := context.WithCancel(j.ctx)
	defer cancel()
	stop := context.AfterFunc(p.base, cancel)
	defer stop()
	if p.cfg.TaskTimeout > 0 {
		var cancelTimeout context.CancelFunc
		ctx, cancelTimeout = context.WithTimeout(ctx, p.cfg.TaskTimeout)
		defer cancelTimeout()
	}

	begin := time.Now()
	err := func() (err error) {
		defer func() {
			if rec := recover(); rec != nil {
				err = apperr.NewPanicError(p.name, "", rec, debug.Stack())
			}
		}()
		return j.task(ctx)
	}()
	p.metrics.record(ctx, err, time.Since(begin))
	if err == nil {
		return
	}
	args := []any{"pool", p.name, "err", err}
	if pe, ok := errors.AsType[*apperr.Error](err); ok && len(pe.Stack) > 0 {
		args = append(args, "stack", string(pe.Stack)) // never in Error()
	}
	p.log.Error(ctx, "worker task failed", args...)
	if p.onError != nil {
		p.onError(ctx, err)
	}
}
