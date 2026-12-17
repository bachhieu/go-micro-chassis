package outbox

import (
	"context"
	"fmt"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// MeterName is the instrumentation scope of the outbox metrics.
const MeterName = "github.com/bachhieu/go-micro-chassis/brokers/outbox"

// Results of chassis_outbox_messages_total.
const (
	resultSent    = "sent"
	resultError   = "error"
	resultGivenUp = "given_up"
)

// metrics are the metrics of one outbox, on the global provider. As named by the
// Prometheus exporter:
//
//	chassis_outbox_messages_total{outbox, result}  result: sent, error, given_up
//	chassis_outbox_pending{outbox}                 messages to send
//	chassis_outbox_failed{outbox}                  messages set aside
//	chassis_outbox_oldest_age_seconds{outbox}      age of the oldest message to send
//
// Every replica reports the last three, about the same table: use max, not sum.
type metrics struct {
	messages metric.Int64Counter
	name     attribute.KeyValue
	reg      metric.Registration

	mu              sync.Mutex
	known           bool // the numbers below have been read
	pending, failed int64
	oldest          time.Duration
}

func newMetrics(name string) (*metrics, error) {
	meter := otel.GetMeterProvider().Meter(MeterName)
	m := &metrics{name: attribute.String("outbox", name)}
	var err error
	if m.messages, err = meter.Int64Counter("chassis.outbox.messages",
		metric.WithDescription("Tries to send a message, by result.")); err != nil {
		return nil, fmt.Errorf("metric: %w", err)
	}
	pending, err := meter.Int64ObservableGauge("chassis.outbox.pending",
		metric.WithDescription("Messages in the table that are to be sent."))
	if err != nil {
		return nil, fmt.Errorf("metric: %w", err)
	}
	failed, err := meter.Int64ObservableGauge("chassis.outbox.failed",
		metric.WithDescription("Messages in the table that were set aside."))
	if err != nil {
		return nil, fmt.Errorf("metric: %w", err)
	}
	oldest, err := meter.Float64ObservableGauge("chassis.outbox.oldest.age", metric.WithUnit("s"),
		metric.WithDescription("Age of the oldest message that is to be sent."))
	if err != nil {
		return nil, fmt.Errorf("metric: %w", err)
	}
	if m.reg, err = meter.RegisterCallback(func(_ context.Context, o metric.Observer) error {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.known {
			o.ObserveInt64(pending, m.pending, metric.WithAttributes(m.name))
			o.ObserveInt64(failed, m.failed, metric.WithAttributes(m.name))
			o.ObserveFloat64(oldest, m.oldest.Seconds(), metric.WithAttributes(m.name))
		}
		return nil
	}, pending, failed, oldest); err != nil {
		return nil, fmt.Errorf("metric: %w", err)
	}
	return m, nil
}

func (m *metrics) count(ctx context.Context, result string) {
	m.messages.Add(ctx, 1, metric.WithAttributes(m.name, attribute.String("result", result)))
}

func (m *metrics) set(pending, failed int64, oldest time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.known, m.pending, m.failed, m.oldest = true, pending, failed, oldest
}

func (m *metrics) forget() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.known = false
}

func (m *metrics) unregister() { _ = m.reg.Unregister() }
