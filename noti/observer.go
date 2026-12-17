package noti

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

const instrumentation = "github.com/bachhieu/go-micro-chassis/noti"

// Observer records the messages that one client sends: a client span, and the
// histogram chassis.noti.send.duration (chassis_noti_send_duration_seconds),
// labeled with channel, client and outcome: ok, rejected or failed. They go to
// the global providers.
type Observer struct {
	channel, client string
	duration        metric.Float64Histogram
}

// NewObserver returns the observer of the client of a channel.
func NewObserver(channel, client string) (*Observer, error) {
	duration, err := otel.Meter(instrumentation).Float64Histogram("chassis.noti.send.duration",
		metric.WithDescription("Time to hand a message to the provider."),
		metric.WithUnit("s"),
		// The default boundaries are for milliseconds.
		metric.WithExplicitBucketBoundaries(0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30))
	if err != nil {
		return nil, fmt.Errorf("noti: histogram: %w", err)
	}
	return &Observer{channel: channel, client: client, duration: duration}, nil
}

// Send runs send and returns its error with the channel and the client. The
// error is recorded in the span, so it must not hold a token or the message.
func (o *Observer) Send(ctx context.Context, send func(context.Context) error) error {
	start := time.Now()
	attrs := []attribute.KeyValue{attribute.String("channel", o.channel), attribute.String("client", o.client)}
	ctx, span := otel.Tracer(instrumentation).Start(ctx, "send "+o.channel,
		trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(attrs...))
	defer span.End()

	err := send(ctx)
	outcome := "ok"
	if err != nil {
		outcome = "failed"
		if errors.Is(err, ErrRejected) {
			outcome = "rejected"
		}
		err = fmt.Errorf("send %s %q: %w", o.channel, o.client, err)
		span.RecordError(err)
		span.SetStatus(codes.Error, outcome)
	}
	o.duration.Record(context.WithoutCancel(ctx), time.Since(start).Seconds(),
		metric.WithAttributes(append(attrs, attribute.String("outcome", outcome))...))
	return err
}
