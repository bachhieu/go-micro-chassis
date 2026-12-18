package inbox

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// MeterName is the instrumentation scope of the inbox metrics.
const MeterName = "github.com/bachhieu/go-micro-chassis/brokers/inbox"

// Results of chassis_inbox_messages_total.
const (
	resultNew       = "new"
	resultDuplicate = "duplicate"
)

// metrics are the metrics of one inbox, on the global provider. As named by the
// Prometheus exporter:
//
//	chassis_inbox_messages_total{inbox, result}  result: new, duplicate
//	chassis_inbox_forgotten_total{inbox}         rows deleted after keep
type metrics struct {
	messages, forgotten metric.Int64Counter
	name                attribute.KeyValue
}

func newMetrics(name string) (*metrics, error) {
	meter := otel.GetMeterProvider().Meter(MeterName)
	m := &metrics{name: attribute.String("inbox", name)}
	var err error
	if m.messages, err = meter.Int64Counter("chassis.inbox.messages",
		metric.WithDescription("Messages claimed by an inbox: new, or a copy of one already handled.")); err != nil {
		return nil, fmt.Errorf("metric: %w", err)
	}
	if m.forgotten, err = meter.Int64Counter("chassis.inbox.forgotten",
		metric.WithDescription("Handled messages deleted from the table once older than keep.")); err != nil {
		return nil, fmt.Errorf("metric: %w", err)
	}
	return m, nil
}

func (m *metrics) count(ctx context.Context, result string) {
	m.messages.Add(ctx, 1, metric.WithAttributes(m.name, attribute.String("result", result)))
}

func (m *metrics) forget(ctx context.Context, n int64) {
	if n > 0 {
		m.forgotten.Add(ctx, n, metric.WithAttributes(m.name))
	}
}
