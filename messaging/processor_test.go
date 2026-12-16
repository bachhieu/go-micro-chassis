package messaging_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/contract"
	"github.com/bachhieu/go-micro-chassis/logger"
	"github.com/bachhieu/go-micro-chassis/messaging"
	"github.com/bachhieu/go-micro-chassis/resilience/retry"
)

var errTransient = errors.New("transient")

func config(deadLetter string) messaging.ConsumerConfig {
	cfg := messaging.DefaultConsumerConfig()
	cfg.Retry = retry.Policy{MaxAttempts: 3, InitialInterval: time.Millisecond, MaxInterval: time.Millisecond, Multiplier: 1}
	cfg.DeadLetter = deadLetter
	return cfg
}

func newProcessor(t *testing.T, h messaging.Handler, cfg messaging.ConsumerConfig, opts ...messaging.ProcessorOption) *messaging.Processor {
	t.Helper()
	p, err := messaging.NewProcessor("test", "orders", h, cfg, append([]messaging.ProcessorOption{messaging.WithLogger(logger.Nop())}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func msg() *messaging.Message {
	return &messaging.Message{ID: "1-0", Topic: "orders", Payload: []byte("{}"), Delivery: 1}
}

func TestProcessOutcomes(t *testing.T) {
	errBad := errors.New("bad payload")
	cases := []struct {
		name       string
		deadLetter string
		handler    func(calls int) error
		want       messaging.Outcome
		wantCalls  int
	}{
		{"ack", "", func(int) error { return nil }, messaging.Ack, 1},
		{"retried then ack", "", func(c int) error {
			if c < 3 {
				return errTransient
			}
			return nil
		}, messaging.Ack, 3},
		{"exhausted to dead letter", "orders.dlq", func(int) error { return errTransient }, messaging.DeadLetter, 3},
		{"exhausted without dead letter", "", func(int) error { return errTransient }, messaging.Drop, 3},
		{"permanent not retried", "orders.dlq", func(int) error { return retry.Permanent(errBad) }, messaging.DeadLetter, 1},
		{"contract 4xx not retried", "orders.dlq", func(int) error { return fmt.Errorf("handle: %w", contract.ErrNotFound) }, messaging.DeadLetter, 1},
		{"contract 429 retried", "orders.dlq", func(int) error { return contract.ErrTooManyRequests }, messaging.DeadLetter, 3},
		{"contract 5xx retried", "orders.dlq", func(int) error { return contract.ErrUnavailable }, messaging.DeadLetter, 3},
		{"panic not retried", "orders.dlq", func(int) error { panic("boom") }, messaging.DeadLetter, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			p := newProcessor(t, func(context.Context, *messaging.Message) error {
				calls++
				return tc.handler(calls)
			}, config(tc.deadLetter))
			got, err := p.Process(context.Background(), msg())
			if got != tc.want || calls != tc.wantCalls {
				t.Fatalf("Process = %s (%v) after %d calls; want %s after %d", got, err, calls, tc.want, tc.wantCalls)
			}
			if (got == messaging.Ack) != (err == nil) {
				t.Fatalf("err = %v with outcome %s", err, got)
			}
		})
	}
}

// A consumer that stops for good cancels the context: the message is not
// acknowledged, so the broker delivers it again.
func TestProcessAbandonsWhenStopping(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	p := newProcessor(t, func(ctx context.Context, _ *messaging.Message) error {
		cancel()
		return ctx.Err()
	}, config("orders.dlq"))
	if got, _ := p.Process(ctx, msg()); got != messaging.Abandon {
		t.Fatalf("Process = %s, want abandon", got)
	}
}

func TestProcessHandlerTimeout(t *testing.T) {
	cfg := config("")
	cfg.HandlerTimeout = 5 * time.Millisecond
	cfg.Retry.MaxAttempts = 1
	p := newProcessor(t, func(ctx context.Context, _ *messaging.Message) error {
		<-ctx.Done()
		return ctx.Err()
	}, cfg)
	got, err := p.Process(context.Background(), msg())
	if got != messaging.Drop || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Process = %s, %v; want drop after the handler timeout", got, err)
	}
}

func TestProcessContinuesPublisherTraceAndCounts(t *testing.T) {
	spans := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans))
	prop := propagation.TraceContext{}
	metrics := chassistest.NewMetrics(t)

	m := msg()
	_, end := messaging.StartPublish(context.Background(), "test", m, tp, prop)
	end(nil)
	if m.Header("traceparent") == "" {
		t.Fatal("StartPublish did not write the trace context")
	}

	p := newProcessor(t, func(context.Context, *messaging.Message) error { return nil }, config(""),
		messaging.WithTracerProvider(tp), messaging.WithPropagator(prop), messaging.WithMeterProvider(metrics.Provider))
	if got, _ := p.Process(context.Background(), m); got != messaging.Ack {
		t.Fatalf("Process = %s", got)
	}

	ended := spans.Ended()
	if len(ended) != 2 {
		t.Fatalf("%d spans, want send and process", len(ended))
	}
	send, process := ended[0], ended[1]
	if send.SpanKind() != trace.SpanKindProducer || process.SpanKind() != trace.SpanKindConsumer {
		t.Fatalf("span kinds = %s, %s", send.SpanKind(), process.SpanKind())
	}
	if process.Parent().SpanID() != send.SpanContext().SpanID() || process.Parent().TraceID() != send.SpanContext().TraceID() {
		t.Fatal("the process span is not a child of the send span")
	}

	v, ok := metrics.Value(t, "chassis.messaging.messages",
		attribute.String("consumer", "orders"),
		attribute.String("messaging.system.name", "test"),
		attribute.String("outcome", "ack"))
	if !ok || v != 1 {
		t.Fatalf("chassis.messaging.messages{outcome=ack} = %v (%v), want 1", v, ok)
	}
}

func TestDeadLetterMessage(t *testing.T) {
	p := newProcessor(t, func(context.Context, *messaging.Message) error { return nil }, config("orders.dlq"))
	m := msg()
	m.SetHeader("tenant", "a")
	m.Delivery = 4
	dl := p.DeadLetterMessage(m, errors.New(strings.Repeat("x", 5000)))
	if dl.Topic != "orders.dlq" || dl.ID != m.ID || string(dl.Payload) != "{}" || dl.Header("tenant") != "a" {
		t.Fatalf("dead letter = %+v", dl)
	}
	if dl.Header(messaging.HeaderDeadLetterTopic) != "orders" || dl.Header(messaging.HeaderDeadLetterDelivery) != "4" ||
		len(dl.Header(messaging.HeaderDeadLetterReason)) != 1024 {
		t.Fatalf("dead letter headers = %v", dl.Headers)
	}
	if _, ok := m.Headers[messaging.HeaderDeadLetterTopic]; ok {
		t.Fatal("DeadLetterMessage changed the original headers")
	}
}

func TestNewProcessorValidates(t *testing.T) {
	if _, err := messaging.NewProcessor("test", "x", nil, messaging.DefaultConsumerConfig()); err == nil {
		t.Fatal("accepted a nil handler")
	}
	bad := messaging.DefaultConsumerConfig()
	bad.Concurrency = 0
	if _, err := messaging.NewProcessor("test", "x", func(context.Context, *messaging.Message) error { return nil }, bad); err == nil {
		t.Fatal("accepted concurrency 0")
	}
	if a, b := messaging.NewID(), messaging.NewID(); len(a) != 32 || a == b {
		t.Fatalf("NewID = %q, %q", a, b)
	}
}
