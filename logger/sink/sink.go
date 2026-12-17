// Package sink is the common part of the modules that send the logs of the
// process to a log server, such as logger/fluentd and logger/loki: a bounded
// queue, batches, retries and the flush at shutdown. An adapter for another
// server implements Sender:
//
//	func New() *sink.Sink { return sink.New("mylogs", &sender{}) }
//
// Register it first, so it stops after the modules whose logs it sends:
//
//	a.Register(fluentd.New(), db)
//
// The records are those of logger.AddSink: after the level, the sampling and
// the redaction of the logger. stdout and the log file keep them too. What is
// logged before Init, or after Stop, is not sent.
package sink

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// MeterName is the instrumentation scope of the sink metrics.
const MeterName = "github.com/bachhieu/go-micro-chassis/logger/sink"

// Section holds one config section per sink, keyed by its name.
const Section = logger.DefaultSection + ".sinks"

// A batch is tried maxAttempts times, waiting firstWait and then twice as long
// each time.
const (
	maxAttempts = 6
	firstWait   = 500 * time.Millisecond
)

// Sink sends the records of the process logger through a Sender. It is a
// module of the app. Create it with New.
type Sink struct {
	name   string
	sender Sender
	cfg    Config

	queue       chan Entry
	dropped     atomic.Int64 // records dropped and not yet reported
	dropCounter metric.Int64Counter
	remove      func() // takes the sink off the logger

	ctx    context.Context //nolint:containedctx // of the sending goroutine, which outlives Init
	cancel context.CancelFunc
	stop   chan struct{} // closed by Stop: send what is queued, then end
	done   chan struct{} // closed when the sending goroutine has ended
}

var _ app.Module = (*Sink)(nil)

// New returns the sink of that name, which sends with sender.
func New(name string, sender Sender) *Sink {
	return &Sink{name: name, sender: sender}
}

// Category returns "logger".
func (s *Sink) Category() string { return "logger" }

// Name returns the sink name.
func (s *Sink) Name() string { return s.name }

// Validate has nothing to check: Init reads the config.
func (s *Sink) Validate(context.Context) error { return nil }

// Init reads the config and starts sending. It does not wait for the server.
func (s *Sink) Init(ctx context.Context) error {
	cfg, err := s.sender.Init(ctx)
	if err != nil {
		return fmt.Errorf("%s: %w", s.name, err)
	}
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("%s: %w", s.name, err)
	}
	logCfg := logger.DefaultConfig()
	if err := config.UnmarshalKey(logger.DefaultSection, &logCfg); err != nil {
		return fmt.Errorf("%s: %w", s.name, err)
	}
	s.dropCounter, err = otel.GetMeterProvider().Meter(MeterName).Int64Counter("chassis.log.dropped",
		metric.WithDescription("Log records a sink did not deliver."))
	if err != nil {
		return fmt.Errorf("%s: metric: %w", s.name, err)
	}

	s.cfg = cfg
	s.queue = make(chan Entry, cfg.QueueSize)
	s.remove, err = logger.AddSink(slog.Default(), newHandler(s, logCfg.AddSource))
	if err != nil {
		return fmt.Errorf("%s: %w", s.name, err)
	}
	s.ctx, s.cancel = context.WithCancel(context.WithoutCancel(ctx))
	s.stop, s.done = make(chan struct{}), make(chan struct{})
	go s.run() //nolint:contextcheck // it outlives Init and uses s.ctx
	return nil
}

// Start returns at once: the sink works since Init.
func (s *Sink) Start(context.Context, func()) error { return nil }

// Check always succeeds: a service whose logs are not delivered still works.
// The log and chassis.log.dropped report the failure.
func (s *Sink) Check(context.Context) error { return nil }

// Stop sends the queued records within the deadline of ctx. It does not fail
// when some are not delivered, but logs how many.
func (s *Sink) Stop(ctx context.Context) error {
	s.remove()
	close(s.stop)
	select {
	case <-s.done:
	case <-ctx.Done():
		s.cancel() // what is left is dropped
		<-s.done
	}
	s.cancel()
	s.reportDropped() //nolint:contextcheck // ctx may be done
	if err := s.sender.Close(); err != nil {
		return fmt.Errorf("%s: %w", s.name, err)
	}
	return nil
}

// enqueue never blocks: it drops e when the queue is full.
func (s *Sink) enqueue(e Entry) {
	select {
	case s.queue <- e:
	default:
		s.drop(1)
	}
}

func (s *Sink) drop(n int) {
	s.dropped.Add(int64(n))
	s.dropCounter.Add(context.Background(), int64(n), metric.WithAttributes(attribute.String("module", s.name)))
}

func (s *Sink) reportDropped() {
	if n := s.dropped.Swap(0); n > 0 {
		logger.Warn(context.Background(), "log records not delivered", "module", s.name, "dropped", n)
	}
}

// run sends batches until Stop was called and the queue is empty.
func (s *Sink) run() {
	defer close(s.done)
	failing := false
	for {
		batch := s.nextBatch()
		if len(batch) == 0 {
			return
		}
		err := s.deliver(batch)
		// One record per change of state: these records go to the sink too.
		switch {
		case err != nil && !failing:
			logger.Warn(s.ctx, "log sink failed", "module", s.name, "err", err)
		case err == nil && failing:
			logger.Info(s.ctx, "log sink recovered", "module", s.name)
		}
		if err == nil {
			s.reportDropped()
		}
		failing = err != nil
	}
}

// nextBatch waits for a record, then for more until the batch is full or
// FlushInterval has passed. Once Stop was called it takes what is queued
// without waiting, and returns nil when there is nothing left.
func (s *Sink) nextBatch() []Entry {
	var batch []Entry
	select {
	case e := <-s.queue:
		batch = append(batch, e)
	case <-s.stop:
	}
	flush := time.NewTimer(s.cfg.FlushInterval)
	defer flush.Stop()
	for len(batch) < s.cfg.BatchSize {
		select {
		case e := <-s.queue:
			batch = append(batch, e)
			continue
		default:
		}
		select { // nothing is queued now
		case e := <-s.queue:
			batch = append(batch, e)
		case <-flush.C:
			return batch
		case <-s.stop:
			return batch
		}
	}
	return batch
}

// deliver sends batch, again after a failure, and drops what it could not
// send. During Stop it tries once.
func (s *Sink) deliver(batch []Entry) error {
	wait := firstWait
	for attempt := 1; ; attempt++ {
		sent, err := s.send(batch)
		batch = batch[sent:]
		if err == nil {
			return nil
		}
		if attempt == maxAttempts || errors.Is(err, ErrRejected) || !s.sleep(wait) {
			s.drop(len(batch))
			return err
		}
		wait *= 2
	}
}

// send calls the sender; a panic in it is an error, not the end of the process.
func (s *Sink) send(batch []Entry) (sent int, err error) {
	defer app.Recover(&err)
	return s.sender.Send(s.ctx, batch) //nolint:wrapcheck // logged with the sink name
}

// sleep waits for d and reports false when Stop was called.
func (s *Sink) sleep(d time.Duration) bool {
	select {
	case <-time.After(d):
		return true
	case <-s.stop:
		return false
	}
}
