package messaging

import (
	"context"
	"crypto/rand"
	"encoding/hex"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	semconv "go.opentelemetry.io/otel/semconv/v1.45.0"
	"go.opentelemetry.io/otel/trace"
)

// NewID returns a random 128-bit ID in hex, for brokers that do not assign
// message IDs.
func NewID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // never fails
	return hex.EncodeToString(b[:])
}

// StartPublish starts the producer span of publishing msg and writes its
// trace context into msg.Headers, so that the consumer span continues the
// trace. Adapters call it in Publish and end the span with the returned
// function and the publish error. tp and prop default to the global ones
// when nil.
func StartPublish(ctx context.Context, system string, msg *Message, tp trace.TracerProvider,
	prop propagation.TextMapPropagator,
) (context.Context, func(err error)) {
	if tp == nil {
		tp = otel.GetTracerProvider()
	}
	if prop == nil {
		prop = otel.GetTextMapPropagator()
	}
	ctx, span := tp.Tracer(instrumentation).Start(ctx, "send "+msg.Topic,
		trace.WithSpanKind(trace.SpanKindProducer),
		trace.WithAttributes(
			semconv.MessagingSystemNameKey.String(system),
			semconv.MessagingOperationTypeSend,
			semconv.MessagingDestinationName(msg.Topic),
		))
	if msg.Headers == nil {
		msg.Headers = make(map[string]string)
	}
	prop.Inject(ctx, propagation.MapCarrier(msg.Headers))
	return ctx, func(err error) {
		if msg.ID != "" {
			span.SetAttributes(semconv.MessagingMessageID(msg.ID))
		}
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "publish failed")
		}
		span.End()
	}
}
