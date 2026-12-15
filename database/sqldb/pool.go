package sqldb

import (
	"context"
	"database/sql"
	"fmt"
	"slices"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/semconv/v1.45.0/dbconv"
)

// meterName is the instrumentation scope of the pool metrics.
const meterName = "github.com/bachhieu/go-micro-chassis/database/sqldb"

// registerPoolMetrics reports the pool stats of db (sql.DBStats) on each
// collection, labeled with the client name and system:
//
//	db.client.connection.count{state: idle|used}  open connections
//	db.client.connection.limit                    MaxOpenConns; 0: no limit
//	chassis.db.connection.waits                   connections waited for
//	chassis.db.connection.wait_time               total time waited, in s
//
// The first two follow the OTel semantic conventions; database/sql reports
// waits only as totals, which have no conventional name.
func registerPoolMetrics(mp metric.MeterProvider, db *sql.DB, attrs ...attribute.KeyValue) (metric.Registration, error) {
	if mp == nil {
		mp = otel.GetMeterProvider()
	}
	meter := mp.Meter(meterName)
	wrap := func(err error) error { return fmt.Errorf("pool metrics: %w", err) }

	count, err := dbconv.NewClientConnectionCountObservable(meter)
	if err != nil {
		return nil, wrap(err)
	}
	limit, err := dbconv.NewClientConnectionLimitObservable(meter)
	if err != nil {
		return nil, wrap(err)
	}
	waits, err := meter.Int64ObservableCounter("chassis.db.connection.waits",
		metric.WithDescription("Connections waited for because the pool was at its limit."),
		metric.WithUnit("{wait}"))
	if err != nil {
		return nil, wrap(err)
	}
	waitTime, err := meter.Float64ObservableCounter("chassis.db.connection.wait_time",
		metric.WithDescription("Total time spent waiting for a connection."),
		metric.WithUnit("s"))
	if err != nil {
		return nil, wrap(err)
	}

	base := metric.WithAttributes(attrs...)
	idle := metric.WithAttributes(slices.Concat(attrs, []attribute.KeyValue{count.AttrClientConnectionState(dbconv.ClientConnectionStateIdle)})...)
	used := metric.WithAttributes(slices.Concat(attrs, []attribute.KeyValue{count.AttrClientConnectionState(dbconv.ClientConnectionStateUsed)})...)
	reg, err := meter.RegisterCallback(func(_ context.Context, o metric.Observer) error {
		s := db.Stats()
		o.ObserveInt64(count.Inst(), int64(s.Idle), idle)
		o.ObserveInt64(count.Inst(), int64(s.InUse), used)
		o.ObserveInt64(limit.Inst(), int64(s.MaxOpenConnections), base)
		o.ObserveInt64(waits, s.WaitCount, base)
		o.ObserveFloat64(waitTime, s.WaitDuration.Seconds(), base)
		return nil
	}, count.Inst(), limit.Inst(), waits, waitTime)
	if err != nil {
		return nil, wrap(err)
	}
	return reg, nil
}
