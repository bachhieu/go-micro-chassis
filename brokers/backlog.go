package brokers

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/bachhieu/go-micro-chassis/logger"
)

// backlogTimeout bounds one backlog query, run on each metrics collection.
const backlogTimeout = 2 * time.Second

// Backlog is how far a consumer is behind its source, as the broker
// reports it.
type Backlog struct {
	// Destination is the stream, topic or queue consumed.
	Destination string
	// Lag is the number of messages not yet delivered to the consumer
	// (group). It is not reported when LagKnown is false.
	Lag      int64
	LagKnown bool
	// Pending is the number of messages delivered but not yet
	// acknowledged. It is not reported when PendingKnown is false.
	Pending      int64
	PendingKnown bool
}

// RegisterBacklog reports the backlog of the consumer as metrics, querying
// it with fn each time the metrics are collected (bounded by 2s). A query
// that fails reports nothing for that collection. Call Unregister on the
// result when the consumer stops.
//
// Metrics, as named by the Prometheus exporter:
//
//	chassis_brokers_consumer_lag{consumer, messaging_system_name, messaging_destination_name}
//	chassis_brokers_consumer_pending{consumer, messaging_system_name, messaging_destination_name}
//
// The broker reports the backlog of the whole consumer group, so every
// replica reports the same value: aggregate with max, not sum.
func (p *Processor) RegisterBacklog(fn func(ctx context.Context) (Backlog, error)) (metric.Registration, error) {
	meter := p.mp.Meter(instrumentation)
	lag, err := meter.Int64ObservableGauge("chassis.brokers.consumer.lag",
		metric.WithDescription("Messages not yet delivered to the consumer group."),
		metric.WithUnit("{message}"))
	if err != nil {
		return nil, fmt.Errorf("brokers: gauge: %w", err)
	}
	pending, err := meter.Int64ObservableGauge("chassis.brokers.consumer.pending",
		metric.WithDescription("Messages delivered to the consumer group but not yet acknowledged."),
		metric.WithUnit("{message}"))
	if err != nil {
		return nil, fmt.Errorf("brokers: gauge: %w", err)
	}
	reg, err := meter.RegisterCallback(func(ctx context.Context, o metric.Observer) error {
		ctx, cancel := context.WithTimeout(ctx, backlogTimeout)
		defer cancel()
		b, err := fn(ctx)
		if err != nil {
			logger.Debug(ctx, "consumer backlog query failed", "module", p.name, "err", err)
			return nil
		}
		attrs := metric.WithAttributes(
			attribute.String("consumer", p.name),
			attribute.String("messaging.system.name", p.system),
			attribute.String("messaging.destination.name", b.Destination))
		if b.LagKnown {
			o.ObserveInt64(lag, b.Lag, attrs)
		}
		if b.PendingKnown {
			o.ObserveInt64(pending, b.Pending, attrs)
		}
		return nil
	}, lag, pending)
	if err != nil {
		return nil, fmt.Errorf("brokers: backlog callback: %w", err)
	}
	return reg, nil
}
