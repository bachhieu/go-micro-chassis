package messaging_test

import (
	"context"
	"errors"
	"testing"

	"go.opentelemetry.io/otel/attribute"

	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/messaging"
)

func TestRegisterBacklogReportsLagAndPending(t *testing.T) {
	t.Parallel()

	metrics := chassistest.NewMetrics(t)
	p := newProcessor(t, func(context.Context, *messaging.Message) error { return nil },
		messaging.DefaultConsumerConfig(), messaging.WithMeterProvider(metrics.Provider))

	backlog := messaging.Backlog{Destination: "orders", Lag: 7, LagKnown: true, Pending: 2}
	var queryErr error
	reg, err := p.RegisterBacklog(func(context.Context) (messaging.Backlog, error) { return backlog, queryErr })
	if err != nil {
		t.Fatal(err)
	}
	attrs := []attribute.KeyValue{
		attribute.String("consumer", "orders"),
		attribute.String("messaging.system.name", "test"),
		attribute.String("messaging.destination.name", "orders"),
	}
	if v, ok := metrics.Value(t, "chassis.messaging.consumer.lag", attrs...); !ok || v != 7 {
		t.Errorf("lag = %v (ok %v), want 7", v, ok)
	}
	if v, ok := metrics.Value(t, "chassis.messaging.consumer.pending", attrs...); !ok || v != 2 {
		t.Errorf("pending = %v (ok %v), want 2", v, ok)
	}

	backlog.LagKnown = false
	if _, ok := metrics.Value(t, "chassis.messaging.consumer.lag", attrs...); ok {
		t.Error("lag reported while unknown")
	}

	queryErr = errors.New("broker down")
	if _, ok := metrics.Value(t, "chassis.messaging.consumer.pending", attrs...); ok {
		t.Error("pending reported after a failed query")
	}

	queryErr = nil
	if err := reg.Unregister(); err != nil {
		t.Fatal(err)
	}
	if _, ok := metrics.Value(t, "chassis.messaging.consumer.pending", attrs...); ok {
		t.Error("backlog reported after Unregister")
	}
}
