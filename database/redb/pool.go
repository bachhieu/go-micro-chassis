package redb

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/redis/go-redis/v9"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	semconv "go.opentelemetry.io/otel/semconv/v1.45.0"
	"go.opentelemetry.io/otel/semconv/v1.45.0/dbconv"
)

// meterName is the instrumentation scope of the pool metrics.
const meterName = "github.com/bachhieu/go-micro-chassis/database/redb"

// registerPoolMetrics reports the pool stats (PoolStats) of every client
// on each collection, labeled with the client name
// (db.client.connection.pool.name) and db.system.name=redis:
//
//	db.client.connection.count{state: idle|used}  open connections
//	db.client.connection.pending_requests         requests waiting for a connection
//	db.client.connection.timeouts                 waits that timed out
//	db.client.connection.limit                    pool_size, when set (per node)
//	chassis.db.connection.waits                   connections waited for
//	chassis.db.connection.wait_time               total time waited, in s
//
// For a cluster client the stats are summed over the nodes.
func registerPoolMetrics(mp metric.MeterProvider, clients map[string]redis.UniversalClient, cfgs map[string]ClientConfig) (metric.Registration, error) {
	if mp == nil {
		mp = otel.GetMeterProvider()
	}
	meter := mp.Meter(meterName)
	wrap := func(err error) error { return fmt.Errorf("pool metrics: %w", err) }

	count, err := dbconv.NewClientConnectionCountObservable(meter)
	if err != nil {
		return nil, wrap(err)
	}
	pending, err := dbconv.NewClientConnectionPendingRequestsObservable(meter)
	if err != nil {
		return nil, wrap(err)
	}
	timeouts, err := dbconv.NewClientConnectionTimeoutsObservable(meter)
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

	type pool struct {
		client          redis.UniversalClient
		size            int
		base, idle, use metric.MeasurementOption
	}
	names := slices.Sorted(maps.Keys(clients))
	pools := make([]pool, len(names))
	for i, name := range names {
		attrs := []attribute.KeyValue{semconv.DBSystemNameRedis, semconv.DBClientConnectionPoolName(name)}
		pools[i] = pool{
			client: clients[name],
			size:   cfgs[name].PoolSize,
			base:   metric.WithAttributes(attrs...),
			idle:   metric.WithAttributes(append(slices.Clone(attrs), count.AttrClientConnectionState(dbconv.ClientConnectionStateIdle))...),
			use:    metric.WithAttributes(append(slices.Clone(attrs), count.AttrClientConnectionState(dbconv.ClientConnectionStateUsed))...),
		}
	}

	reg, err := meter.RegisterCallback(func(_ context.Context, o metric.Observer) error {
		for _, p := range pools {
			s := p.client.PoolStats()
			o.ObserveInt64(count.Inst(), int64(s.IdleConns), p.idle)
			o.ObserveInt64(count.Inst(), int64(s.TotalConns)-int64(s.IdleConns), p.use)
			o.ObserveInt64(pending.Inst(), int64(s.PendingRequests), p.base)
			o.ObserveInt64(timeouts.Inst(), int64(s.Timeouts), p.base)
			if p.size > 0 {
				o.ObserveInt64(limit.Inst(), int64(p.size), p.base)
			}
			o.ObserveInt64(waits, int64(s.WaitCount), p.base)
			o.ObserveFloat64(waitTime, float64(s.WaitDurationNs)/1e9, p.base)
		}
		return nil
	}, count.Inst(), pending.Inst(), timeouts.Inst(), limit.Inst(), waits, waitTime)
	if err != nil {
		return nil, wrap(err)
	}
	return reg, nil
}
