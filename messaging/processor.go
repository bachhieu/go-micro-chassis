package messaging

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	semconv "go.opentelemetry.io/otel/semconv/v1.45.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/app/apperr"
	"github.com/bachhieu/go-micro-chassis/contract"
	"github.com/bachhieu/go-micro-chassis/logger"
	"github.com/bachhieu/go-micro-chassis/resilience/retry"
)

const instrumentation = "github.com/bachhieu/go-micro-chassis/messaging"

// maxReasonLen bounds the dead letter reason header.
const maxReasonLen = 1024

// ConsumerConfig is the processing part of a consumer's config, the same
// for every adapter; adapters embed it in their config.
type ConsumerConfig struct {
	// Concurrency is the number of messages handled at once. Above 1,
	// messages are not handled in order.
	Concurrency int `koanf:"concurrency"`
	// HandlerTimeout bounds one call of the handler; 0 means no timeout.
	HandlerTimeout time.Duration `koanf:"handler_timeout"`
	// Retry is the in-process retry policy of a failing handler.
	Retry retry.Policy `koanf:"retry"`
	// DeadLetter is the stream or topic that gets the messages the handler
	// gave up on. Empty drops them, with an error log: set it in
	// production.
	DeadLetter string `koanf:"dead_letter"`
}

// DefaultConsumerConfig returns 1 handler at a time, a 30s handler
// timeout, retry.DefaultPolicy and no dead letter destination.
func DefaultConsumerConfig() ConsumerConfig {
	return ConsumerConfig{Concurrency: 1, HandlerTimeout: 30 * time.Second, Retry: retry.DefaultPolicy()}
}

// Validate reports a config that cannot run.
func (c ConsumerConfig) Validate() error {
	var errs []error
	if c.Concurrency < 1 {
		errs = append(errs, errors.New("concurrency must be >= 1"))
	}
	if c.HandlerTimeout < 0 {
		errs = append(errs, errors.New("handler_timeout must be >= 0"))
	}
	if err := c.Retry.Validate(); err != nil {
		errs = append(errs, fmt.Errorf("retry: %w", err))
	}
	return errors.Join(errs...)
}

// Outcome is what a consumer does with a processed message.
type Outcome int

const (
	// Ack means the handler succeeded: acknowledge the message.
	Ack Outcome = iota
	// DeadLetter means the handler gave up: write the message to the dead
	// letter destination (DeadLetterMessage), then acknowledge it.
	DeadLetter
	// Drop means the handler gave up and there is no dead letter destination:
	// acknowledge the message.
	Drop
	// Abandon means the consumer is stopping: do not acknowledge the message,
	// so that the broker delivers it again.
	Abandon
)

func (o Outcome) String() string {
	switch o {
	case Ack:
		return "ack"
	case DeadLetter:
		return "dead_letter"
	case Drop:
		return "drop"
	default:
		return "abandon"
	}
}

// ProcessorOption configures a Processor.
type ProcessorOption func(*Processor)

// WithLogger sets the logger; the default is logger.Default().
func WithLogger(l logger.Logger) ProcessorOption {
	return func(p *Processor) {
		if l != nil {
			p.log = l
		}
	}
}

// WithTracerProvider sets the tracer provider; the default is the global
// one.
func WithTracerProvider(tp trace.TracerProvider) ProcessorOption {
	return func(p *Processor) { p.tp = tp }
}

// WithMeterProvider sets the meter provider; the default is the global
// one.
func WithMeterProvider(mp metric.MeterProvider) ProcessorOption {
	return func(p *Processor) { p.mp = mp }
}

// WithPropagator sets the propagator that reads the trace context from the
// headers; the default is the global one.
func WithPropagator(prop propagation.TextMapPropagator) ProcessorOption {
	return func(p *Processor) { p.prop = prop }
}

// Processor runs a handler on one delivered message the way every
// consumer does: a consumer span, the retry policy, the handler timeout,
// panic recovery, logs and metrics. Adapters call Process and act on the
// Outcome. It is safe for concurrent use.
type Processor struct {
	system  string
	name    string
	handler Handler
	cfg     ConsumerConfig

	log  logger.Logger
	tp   trace.TracerProvider
	mp   metric.MeterProvider
	prop propagation.TextMapPropagator

	tracer   trace.Tracer
	messages metric.Int64Counter
	duration metric.Float64Histogram
}

// NewProcessor returns the processor of the consumer name. system is the
// messaging.system of the spans, such as "redis" or "mqtt".
func NewProcessor(system, name string, handler Handler, cfg ConsumerConfig, opts ...ProcessorOption) (*Processor, error) {
	if handler == nil {
		return nil, errors.New("messaging: nil handler")
	}
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("messaging: consumer %s: %w", name, err)
	}
	p := &Processor{system: system, name: name, handler: handler, cfg: cfg, log: logger.Default()}
	for _, opt := range opts {
		opt(p)
	}
	if p.tp == nil {
		p.tp = otel.GetTracerProvider()
	}
	if p.mp == nil {
		p.mp = otel.GetMeterProvider()
	}
	if p.prop == nil {
		p.prop = otel.GetTextMapPropagator()
	}
	p.tracer = p.tp.Tracer(instrumentation)
	meter := p.mp.Meter(instrumentation)
	var err error
	if p.messages, err = meter.Int64Counter("chassis.messaging.messages",
		metric.WithDescription("Messages processed by a consumer, by outcome."),
		metric.WithUnit("{message}")); err != nil {
		return nil, fmt.Errorf("messaging: counter: %w", err)
	}
	if p.duration, err = meter.Float64Histogram("chassis.messaging.process.duration",
		metric.WithDescription("Time to process a message, retries included."),
		metric.WithUnit("s")); err != nil {
		return nil, fmt.Errorf("messaging: histogram: %w", err)
	}
	return p, nil
}

// Config returns the consumer config.
func (p *Processor) Config() ConsumerConfig { return p.cfg }

// Process runs the handler on msg, with retries, until it succeeds, gives
// up or ctx ends. ctx ends when the consumer stops for good; the outcome
// is then Abandon unless the handler already succeeded. The error is the
// last handler error for DeadLetter and Drop, and why it stopped for
// Abandon.
func (p *Processor) Process(ctx context.Context, msg *Message) (Outcome, error) {
	start := time.Now()
	ctx = p.prop.Extract(ctx, propagation.MapCarrier(msg.Headers))
	ctx, span := p.tracer.Start(ctx, "process "+msg.Topic,
		trace.WithSpanKind(trace.SpanKindConsumer),
		trace.WithAttributes(
			semconv.MessagingSystemNameKey.String(p.system),
			semconv.MessagingOperationTypeProcess,
			semconv.MessagingDestinationName(msg.Topic),
			semconv.MessagingMessageID(msg.ID),
			semconv.MessagingConsumerGroupName(p.name),
		))
	defer span.End()

	attempts := 0
	var last error // the last handler error, without the retry wrapping
	err := retry.Do(ctx, p.cfg.Retry, func(ctx context.Context) error {
		attempts++
		last = p.call(ctx, msg)
		return last
	}, retry.WithOnRetry(func(attempt int, err error, wait time.Duration) {
		p.log.Warn(ctx, "message handler failed, retrying", "consumer", p.name,
			"topic", msg.Topic, "message_id", msg.ID, "attempt", attempt, "wait", wait, "err", err)
	}))

	outcome := Ack
	if err != nil && last != nil && ctx.Err() == nil {
		err = last
	}
	switch {
	case err == nil:
	case ctx.Err() != nil:
		outcome = Abandon
		p.log.Warn(ctx, "message abandoned: consumer stopping", "consumer", p.name,
			"topic", msg.Topic, "message_id", msg.ID, "err", err)
	case p.cfg.DeadLetter != "":
		outcome = DeadLetter
		p.log.Error(ctx, "message handler gave up, dead-lettering", "consumer", p.name, "topic", msg.Topic,
			"message_id", msg.ID, "attempts", attempts, "dead_letter", p.cfg.DeadLetter, "err", err)
	default:
		outcome = Drop
		p.log.Error(ctx, "message handler gave up, message dropped: no dead_letter configured",
			"consumer", p.name, "topic", msg.Topic, "message_id", msg.ID, "attempts", attempts, "err", err)
	}

	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, outcome.String())
	}
	attrs := metric.WithAttributes(
		attribute.String("consumer", p.name),
		attribute.String("messaging.system.name", p.system),
		attribute.String("outcome", outcome.String()),
	)
	p.messages.Add(context.WithoutCancel(ctx), 1, attrs)
	p.duration.Record(context.WithoutCancel(ctx), time.Since(start).Seconds(), attrs)
	return outcome, err
}

// call runs the handler once, with the handler timeout, and marks the errors
// that another attempt cannot fix as permanent.
func (p *Processor) call(ctx context.Context, msg *Message) (err error) {
	if p.cfg.HandlerTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, p.cfg.HandlerTimeout)
		defer cancel()
	}
	defer func() {
		if isPermanent(err) {
			err = retry.Permanent(err)
		}
	}()
	defer app.Recover(&err)
	return p.handler(ctx, msg)
}

// isPermanent reports whether another attempt would fail the same way: after
// a panic, or when the message itself is at fault (a contract.Error 4xx).
// KindTooManyRequests only asks to come back later.
func isPermanent(err error) bool {
	if errors.Is(err, apperr.ErrPanic) {
		return true
	}
	var e *contract.Error
	return errors.As(err, &e) && e.Kind() < contract.KindInternal && e.Kind() != contract.KindTooManyRequests
}

// DeadLetterMessage returns the copy of msg to write to the dead letter
// destination: same ID, payload and headers, plus the HeaderDeadLetter*
// headers.
func (p *Processor) DeadLetterMessage(msg *Message, cause error) *Message {
	headers := make(map[string]string, len(msg.Headers)+3)
	for k, v := range msg.Headers {
		headers[k] = v
	}
	reason := ""
	if cause != nil {
		reason = cause.Error()
	}
	if len(reason) > maxReasonLen {
		reason = reason[:maxReasonLen]
	}
	headers[HeaderDeadLetterTopic] = msg.Topic
	headers[HeaderDeadLetterReason] = reason
	headers[HeaderDeadLetterDelivery] = strconv.Itoa(msg.Delivery)
	return &Message{ID: msg.ID, Topic: p.cfg.DeadLetter, Payload: msg.Payload, Headers: headers}
}
