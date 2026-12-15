package observability

import (
	"context"
	"errors"
	"fmt"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/bachhieu/go-micro-chassis/config"
)

// Section is the config section of the module.
const Section = "observability"

// Config is the section observability.
type Config struct {
	Tracing TracingConfig `koanf:"tracing"`
}

// TracingConfig is observability.tracing:
//
//	observability:
//	  tracing:
//	    enabled: true
//	    protocol: grpc                          # grpc | http
//	    endpoint: http://otel-collector:4317    # empty: OTEL_EXPORTER_OTLP_ENDPOINT, then localhost
//	    sampling_ratio: 0.1
type TracingConfig struct {
	// Enabled exports spans over OTLP. When false, no span is recorded,
	// but the incoming trace context is still read and passed on, so the
	// logs keep the caller's trace ID.
	Enabled bool `koanf:"enabled"`
	// Protocol is grpc (port 4317) or http (port 4318).
	Protocol string `koanf:"protocol" validate:"oneof=grpc http"`
	// Endpoint is the collector URL; http:// means no TLS. Empty means the
	// OTEL_EXPORTER_OTLP_ENDPOINT environment variable, then the
	// exporter's localhost default.
	Endpoint string `koanf:"endpoint"`
	// SamplingRatio is the share of new traces recorded, 0 to 1. A request
	// that comes with a trace keeps the caller's decision.
	SamplingRatio float64 `koanf:"sampling_ratio" validate:"gte=0,lte=1"`
}

// DefaultConfig returns tracing off, OTLP over gRPC, every trace sampled.
func DefaultConfig() Config {
	return Config{Tracing: TracingConfig{Protocol: "grpc", SamplingRatio: 1}}
}

// WithConfig sets the config and skips the config section.
func WithConfig(c Config) Option {
	return func(p *Provider) { p.cfg, p.cfgSet = c, true }
}

// readConfig reads the section unless WithConfig was given.
func (p *Provider) readConfig() (Config, error) {
	cfg := p.cfg
	if p.cfgSet {
		return cfg, nil
	}
	if err := config.UnmarshalKey(Section, &cfg); err != nil && !errors.Is(err, config.ErrNotInitialized) {
		return cfg, fmt.Errorf("observability: %w", err)
	}
	return cfg, nil
}

// propagator reads and writes W3C traceparent, tracestate and baggage.
func propagator() propagation.TextMapPropagator {
	return propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{})
}

// newTracerProvider returns the SDK tracer provider exporting over OTLP.
// The exporter connects lazily: Init does not wait for the collector.
func newTracerProvider(ctx context.Context, cfg TracingConfig, res *resource.Resource) (*sdktrace.TracerProvider, error) {
	var (
		exporter sdktrace.SpanExporter
		err      error
	)
	switch cfg.Protocol {
	case "http":
		var opts []otlptracehttp.Option
		if cfg.Endpoint != "" {
			opts = append(opts, otlptracehttp.WithEndpointURL(cfg.Endpoint))
		}
		exporter, err = otlptracehttp.New(ctx, opts...)
	default:
		var opts []otlptracegrpc.Option
		if cfg.Endpoint != "" {
			opts = append(opts, otlptracegrpc.WithEndpointURL(cfg.Endpoint))
		}
		exporter, err = otlptracegrpc.New(ctx, opts...)
	}
	if err != nil {
		return nil, fmt.Errorf("observability: otlp exporter: %w", err)
	}
	return sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exporter),
		sdktrace.WithResource(res),
		sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.TraceIDRatioBased(cfg.SamplingRatio))),
	), nil
}

// setGlobalTracing installs the propagator and, when tp is not nil, the
// tracer provider.
func setGlobalTracing(tp *sdktrace.TracerProvider) {
	otel.SetTextMapPropagator(propagator())
	if tp != nil {
		otel.SetTracerProvider(tp)
	}
}
