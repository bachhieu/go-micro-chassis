// Package observability installs the OpenTelemetry metrics SDK for a
// service and exports the metrics in the Prometheus format. It is an app
// module: register it first, so every other module reports to it.
//
//	obs := observability.New()
//	a := app.New()
//	_ = a.Register(obs, db)
//	_ = chassis.New(a, api, admin.New(a, admin.WithHandler("GET /metrics", obs.Handler()))).Serve()
//
// The core packages (app, worker, scheduler, ...) only use the OTel API and
// report to the global meter provider; Init sets it, so their metrics, and
// those of any instrumented library, appear on Handler. Go runtime and
// process metrics are included. The resource (service.name,
// service.version, service.instance.id, deployment.environment.name) comes
// from the app config.
package observability

import (
	"context"
	"fmt"
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	otelprom "go.opentelemetry.io/otel/exporters/prometheus"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"

	"github.com/bachhieu/go-micro-chassis/app"
)

// Provider is the metrics SDK of the service. It implements app.Module.
type Provider struct {
	name     string
	registry *prometheus.Registry
	handler  http.Handler
	global   bool

	mp *sdkmetric.MeterProvider // built by Init
}

var _ app.Module = (*Provider)(nil)

// Option configures a Provider.
type Option func(*Provider)

// WithoutGlobal keeps the global meter provider unchanged; pass
// MeterProvider to the code to measure instead. Meant for tests.
func WithoutGlobal() Option { return func(p *Provider) { p.global = false } }

// New returns a Provider. Its Handler serves an empty registry until Init.
func New(opts ...Option) *Provider {
	reg := prometheus.NewRegistry()
	p := &Provider{
		name:     "observability",
		registry: reg,
		handler:  promhttp.HandlerFor(reg, promhttp.HandlerOpts{Registry: reg}),
		global:   true,
	}
	for _, opt := range opts {
		opt(p)
	}
	return p
}

// Name returns "observability".
func (p *Provider) Name() string { return p.name }

// Handler serves the metrics in the Prometheus text format, for /metrics.
func (p *Provider) Handler() http.Handler { return p.handler }

// MeterProvider returns the SDK provider, nil before Init.
func (p *Provider) MeterProvider() metric.MeterProvider {
	if p.mp == nil {
		return nil
	}
	return p.mp
}

// Init builds the SDK with the Prometheus exporter and, unless
// WithoutGlobal, makes it the global meter provider.
func (p *Provider) Init(ctx context.Context) error {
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
	p.mp = sdkmetric.NewMeterProvider(sdkmetric.WithReader(exporter), sdkmetric.WithResource(res))
	if p.global {
		// The global provider forwards to the first SDK set; instruments
		// created before Init (by app.New, ...) follow it as well.
		otel.SetMeterProvider(p.mp)
	}
	return nil
}

// Start has no background work: the exporter answers on scrape. Returning
// nil without calling ready makes it a passive module, ready at once.
func (p *Provider) Start(context.Context, func()) error { return nil }

// Stop shuts the SDK down. The global provider keeps pointing at it and
// records nothing more.
func (p *Provider) Stop(ctx context.Context) error {
	if p.mp == nil {
		return nil
	}
	if err := p.mp.Shutdown(ctx); err != nil {
		return fmt.Errorf("observability: shutdown: %w", err)
	}
	return nil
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
