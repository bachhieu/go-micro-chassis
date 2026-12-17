// Package observability installs the OpenTelemetry SDK for a service: metrics
// served in the Prometheus format and pushed over OTLP when
// observability.metrics.enabled is set, and traces exported over OTLP when
// observability.tracing.enabled is set, and log records exported over OTLP
// when observability.logs.enabled is set. It is an app module: register it
// first, so every other module reports to it.
//
//	obs := observability.New()
//	a := app.Instance()
//	_ = a.Register(obs, db)
//	_ = chassis.New(a, transport.New(api), transport.New(admin.New(a, admin.WithHandler("GET /metrics", obs.Handler())))).Serve()
//
// The core packages (app, worker, scheduler, ...) only use the OTel API and
// report to the global meter provider; Init sets it, so their metrics, and
// those of any instrumented library, appear on Handler. Go runtime and
// process metrics are included. The transports (http, fiber, grpc) read the
// W3C traceparent of incoming requests through the global propagator Init
// sets, and the logger adds the trace_id of the current span to every
// record. With logs enabled, slog.Default keeps writing to stdout (and the
// log file) and also sends each record to the OTel logger provider, as a
// sink of the logger (logger.AddSink): same level, sampling, context
// attributes (request_id, ...) and redaction, with the trace context of the
// record's ctx.
// The resource (service.name,
// service.version, service.instance.id, deployment.environment.name) comes
// from the app config.
package observability

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	otelprom "go.opentelemetry.io/otel/exporters/prometheus"
	otellog "go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/metric"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// flushTimeout bounds the last export, in Stop: a collector that does not
// answer must not hold the shutdown back. The exporters alone would retry for
// 10s per signal.
const flushTimeout = 5 * time.Second

// Provider is the OpenTelemetry SDK of the service. It implements app.Module.
type Provider struct {
	name     string
	registry *prometheus.Registry
	handler  http.Handler
	global   bool

	cfg    Config
	cfgSet bool

	mp *sdkmetric.MeterProvider // built by Init
	tp *sdktrace.TracerProvider // built by Init when tracing is enabled
	lp *sdklog.LoggerProvider   // built by Init when logs are enabled

	removeSink func() // removes the log sink added by Init; nil when none

	stopOnce sync.Once
}

var _ app.Module = (*Provider)(nil)

// Option configures a Provider.
type Option func(*Provider)

// WithoutGlobal keeps the global providers and the propagator unchanged
// and adds no sink to slog.Default; pass MeterProvider, TracerProvider and
// LoggerProvider to the code to measure instead. Meant for tests.
func WithoutGlobal() Option { return func(p *Provider) { p.global = false } }

// New returns a Provider. Its Handler serves an empty registry until Init.
func New(opts ...Option) *Provider {
	reg := prometheus.NewRegistry()
	p := &Provider{
		name:     "observability",
		registry: reg,
		handler:  promhttp.HandlerFor(reg, promhttp.HandlerOpts{Registry: reg}),
		global:   true,
		cfg:      DefaultConfig(),
	}
	for _, opt := range opts {
		opt(p)
	}
	return p
}

// Name returns "observability".
func (p *Provider) Name() string { return p.name }

// Category returns "observability".
func (*Provider) Category() string { return "observability" }

// Validate does nothing: Init reads and validates the config.
func (*Provider) Validate(context.Context) error { return nil }

// Check returns nil: it has no health check of its own.
func (*Provider) Check(context.Context) error { return nil }

// Handler serves the metrics in the Prometheus text format, for /metrics.
func (p *Provider) Handler() http.Handler { return p.handler }

// MeterProvider returns the SDK provider, nil before Init.
func (p *Provider) MeterProvider() metric.MeterProvider {
	if p.mp == nil {
		return nil
	}
	return p.mp
}

// TracerProvider returns the SDK tracer provider, nil before Init or when
// tracing is off.
func (p *Provider) TracerProvider() trace.TracerProvider {
	if p.tp == nil {
		return nil
	}
	return p.tp
}

// LoggerProvider returns the SDK logger provider, nil before Init or when
// logs are off.
func (p *Provider) LoggerProvider() otellog.LoggerProvider {
	if p.lp == nil {
		return nil
	}
	return p.lp
}

// Init reads the config section, builds the SDK with the Prometheus
// exporter and the OTLP trace and log exporters and, unless WithoutGlobal,
// makes them the global providers, with the W3C propagator, and adds the
// logger provider as a sink of slog.Default.
func (p *Provider) Init(ctx context.Context) error {
	cfg, err := p.readConfig()
	if err != nil {
		return err
	}
	p.cfg = cfg
	if err := p.registry.Register(collectors.NewGoCollector()); err != nil {
		return fmt.Errorf("observability: go collector: %w", err)
	}
	if err := p.registry.Register(collectors.NewProcessCollector(collectors.ProcessCollectorOpts{})); err != nil {
		return fmt.Errorf("observability: process collector: %w", err)
	}
	exporter, err := otelprom.New(otelprom.WithRegisterer(p.registry))
	if err != nil {
		return fmt.Errorf("observability: prometheus exporter: %w", err)
	}
	res, err := serviceResource(ctx)
	if err != nil {
		return err
	}
	opts := []sdkmetric.Option{
		sdkmetric.WithReader(exporter), sdkmetric.WithResource(res),
		sdkmetric.WithCardinalityLimit(cfg.Metrics.CardinalityLimit),
	}
	if cfg.Metrics.Enabled {
		reader, err := newMetricReader(ctx, cfg.Metrics)
		if err != nil {
			return err
		}
		opts = append(opts, sdkmetric.WithReader(reader))
	}
	p.mp = sdkmetric.NewMeterProvider(opts...)
	if cfg.Tracing.Enabled {
		if p.tp, err = newTracerProvider(ctx, cfg.Tracing, res); err != nil {
			return err
		}
	}
	var withSource bool
	if cfg.Logs.Enabled {
		if withSource, err = addSource(); err != nil {
			return err
		}
		if p.lp, err = newLoggerProvider(ctx, cfg.Logs, res); err != nil {
			return err
		}
	}
	if p.global {
		// The global providers forward to the first SDK set; instruments
		// and tracers created before Init (by app.Instance, ...) follow it.
		otel.SetMeterProvider(p.mp)
		setGlobalTracing(p.tp)
		if p.lp != nil {
			otel.SetLoggerProvider(p.lp)
			remove, err := bridgeSlog(p.lp, withSource)
			if err != nil {
				logger.Default().Warn(ctx, "log records not exported: slog.Default is not set by logger.Init", "module", p.name, "err", err)
			}
			p.removeSink = remove
		}
	}
	return nil
}

// Start has no background work: the exporter answers on scrape. Returning
// nil without calling ready makes it a passive module, ready at once.
func (p *Provider) Start(context.Context, func()) error { return nil }

// Stop removes the log sink added by Init, then flushes the pending log
// records, spans and metrics and shuts the SDK down, within 5s or the deadline
// of ctx, whichever comes first. The global providers keep pointing at it and
// record nothing more.
//
// It always returns nil: telemetry that could not be delivered is lost and
// logged at warn level, but the service itself stopped well. Another call
// waits for the first one.
func (p *Provider) Stop(ctx context.Context) error {
	p.stopOnce.Do(func() {
		if err := p.shutdown(ctx); err != nil {
			logger.Default().Warn(ctx, "last telemetry not exported", "module", p.name, "err", err)
		}
	})
	return nil
}

func (p *Provider) shutdown(ctx context.Context) error {
	// Unhook slog first: no record reaches the logger provider once it is
	// shut down, and the records logged until now are in its batch.
	if p.removeSink != nil {
		p.removeSink()
		p.removeSink = nil
	}
	ctx, cancel := context.WithTimeout(ctx, flushTimeout)
	defer cancel()

	// At the same time: each signal may have its own collector, and a dead one
	// must not use up the time of the others.
	var (
		wg   sync.WaitGroup
		errs [3]error
	)
	flush := func(i int, signal string, shutdown func(context.Context) error) {
		wg.Go(func() {
			if err := app.Safe(func() error { return shutdown(ctx) })(); err != nil {
				errs[i] = fmt.Errorf("%s: %w", signal, err)
			}
		})
	}
	if p.lp != nil {
		flush(0, "logs", p.lp.Shutdown)
	}
	if p.tp != nil {
		flush(1, "traces", p.tp.Shutdown)
	}
	if p.mp != nil {
		flush(2, "metrics", p.mp.Shutdown)
	}
	wg.Wait()
	return errors.Join(errs[:]...)
}

// serviceResource describes the service from the app config in ctx.
func serviceResource(ctx context.Context) (*resource.Resource, error) {
	var attrs []attribute.KeyValue
	if c, ok := app.ConfigFromContext(ctx); ok {
		for key, value := range map[string]string{
			"service.name":                c.Name,
			"service.version":             c.Version,
			"service.instance.id":         c.InstanceID,
			"deployment.environment.name": c.Environment,
		} {
			if value != "" {
				attrs = append(attrs, attribute.String(key, value))
			}
		}
	}
	res, err := resource.Merge(resource.Default(), resource.NewSchemaless(attrs...))
	if err != nil {
		return nil, fmt.Errorf("observability: resource: %w", err)
	}
	return res, nil
}
