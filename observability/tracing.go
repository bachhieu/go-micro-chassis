package observability

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/bachhieu/go-micro-chassis/config"
)

// Section is the config section of the module.
const Section = "observability"

// DefaultCardinalityLimit is the default of
// observability.metrics.cardinality_limit, the OTel SDK's own default.
const DefaultCardinalityLimit = 2000

// Config is the section observability.
type Config struct {
	Tracing TracingConfig `koanf:"tracing"`
	Metrics MetricsConfig `koanf:"metrics"`
	Logs    LogsConfig    `koanf:"logs"`
}

// LogsConfig is observability.logs: it also sends the slog records over
// OTLP; stdout (and the log file) keep getting them.
//
//	observability:
//	  logs:
//	    enabled: true
//	    protocol: grpc                          # grpc | http
//	    endpoint: http://otel-collector:4317    # empty: OTEL_EXPORTER_OTLP_ENDPOINT, then localhost
type LogsConfig struct {
	// Enabled exports the log records over OTLP, after the redaction of
	// the logger.
	Enabled bool `koanf:"enabled"`
	// Protocol is grpc (port 4317) or http (port 4318).
	Protocol string `koanf:"protocol" validate:"oneof=grpc http"`
	// Endpoint is the collector URL; http:// means no TLS. Empty means the
	// OTEL_EXPORTER_OTLP_ENDPOINT environment variable, then the
	// exporter's localhost default.
	Endpoint string `koanf:"endpoint"`
}

// MetricsConfig is observability.metrics: it pushes the metrics over OTLP,
// next to the Prometheus Handler, which keeps serving them, and caps their
// cardinality.
//
//	observability:
//	  metrics:
//	    enabled: true
//	    protocol: grpc                          # grpc | http
//	    endpoint: http://otel-collector:4317    # empty: OTEL_EXPORTER_OTLP_ENDPOINT, then localhost
//	    interval: 30s
//	    cardinality_limit: 2000                 # attribute sets per metric; 0: no limit
type MetricsConfig struct {
	// Enabled pushes the metrics over OTLP every Interval.
	Enabled bool `koanf:"enabled"`
	// Protocol is grpc (port 4317) or http (port 4318).
	Protocol string `koanf:"protocol" validate:"oneof=grpc http"`
	// Endpoint is the collector URL; http:// means no TLS. Empty means the
	// OTEL_EXPORTER_OTLP_ENDPOINT environment variable, then the
	// exporter's localhost default.
	Endpoint string `koanf:"endpoint"`
	// Interval is the time between two pushes.
	Interval time.Duration `koanf:"interval" validate:"gt=0"`
	// CardinalityLimit caps the attribute sets (series) of each metric,
	// on /metrics and in the push alike. Past it, new attribute sets are
	// added to one series with otel_metric_overflow="true", so totals stay
	// right but the detail is lost: that series means a label has
	// unbounded values. 0 means no limit.
	CardinalityLimit int `koanf:"cardinality_limit" validate:"gte=0"`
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

// DefaultConfig returns tracing, the metrics push and the logs export off,
// OTLP over gRPC, every trace sampled, a push every 30s.
func DefaultConfig() Config {
	return Config{
		Tracing: TracingConfig{Protocol: "grpc", SamplingRatio: 1},
		Metrics: MetricsConfig{Protocol: "grpc", Interval: 30 * time.Second, CardinalityLimit: DefaultCardinalityLimit},
		Logs:    LogsConfig{Protocol: "grpc"},
	}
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
			opts = append(opts, otlptracehttp.WithEndpointURL(signalURL(cfg.Endpoint, "traces")))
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

// newMetricReader returns the reader pushing the metrics over OTLP every
// cfg.Interval. Like the trace exporter, it connects lazily.
func newMetricReader(ctx context.Context, cfg MetricsConfig) (sdkmetric.Reader, error) {
	var (
		exporter sdkmetric.Exporter
		err      error
	)
	switch cfg.Protocol {
	case "http":
		var opts []otlpmetrichttp.Option
		if cfg.Endpoint != "" {
			opts = append(opts, otlpmetrichttp.WithEndpointURL(signalURL(cfg.Endpoint, "metrics")))
		}
		exporter, err = otlpmetrichttp.New(ctx, opts...)
	default:
		var opts []otlpmetricgrpc.Option
		if cfg.Endpoint != "" {
			opts = append(opts, otlpmetricgrpc.WithEndpointURL(cfg.Endpoint))
		}
		exporter, err = otlpmetricgrpc.New(ctx, opts...)
	}
	if err != nil {
		return nil, fmt.Errorf("observability: otlp metric exporter: %w", err)
	}
	return sdkmetric.NewPeriodicReader(exporter, sdkmetric.WithInterval(cfg.Interval)), nil
}

// signalURL is the URL the OTLP HTTP exporters post a signal to: the
// collector base URL followed by /v1/<signal>, as with
// OTEL_EXPORTER_OTLP_ENDPOINT. The exporters themselves take a full URL.
func signalURL(base, signal string) string {
	return strings.TrimSuffix(base, "/") + "/v1/" + signal
}
