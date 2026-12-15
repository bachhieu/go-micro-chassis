package observability

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"go.opentelemetry.io/contrib/bridges/otelslog"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploggrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	"go.opentelemetry.io/otel/sdk/resource"

	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// scopeName is the instrumentation scope of the log records sent from slog.
const scopeName = "github.com/bachhieu/go-micro-chassis/observability"

// newLoggerProvider returns the SDK logger provider exporting over OTLP in
// batches. Like the trace exporter, the exporter connects lazily.
func newLoggerProvider(ctx context.Context, cfg LogsConfig, res *resource.Resource) (*sdklog.LoggerProvider, error) {
	var (
		exporter sdklog.Exporter
		err      error
	)
	switch cfg.Protocol {
	case "http":
		var opts []otlploghttp.Option
		if cfg.Endpoint != "" {
			opts = append(opts, otlploghttp.WithEndpointURL(signalURL(cfg.Endpoint, "logs")))
		}
		exporter, err = otlploghttp.New(ctx, opts...)
	default:
		var opts []otlploggrpc.Option
		if cfg.Endpoint != "" {
			opts = append(opts, otlploggrpc.WithEndpointURL(cfg.Endpoint))
		}
		exporter, err = otlploggrpc.New(ctx, opts...)
	}
	if err != nil {
		return nil, fmt.Errorf("observability: otlp log exporter: %w", err)
	}
	return sdklog.NewLoggerProvider(
		sdklog.WithProcessor(sdklog.NewBatchProcessor(exporter)),
		sdklog.WithResource(res),
	), nil
}

// addSource reports whether the logger section (logger.DefaultSection)
// asks for the source location, which the exported records then carry too.
func addSource() (bool, error) {
	cfg := logger.DefaultConfig()
	if err := config.UnmarshalKey(logger.DefaultSection, &cfg); err != nil && !errors.Is(err, config.ErrNotInitialized) {
		return false, fmt.Errorf("observability: logs: %w", err)
	}
	return cfg.AddSource, nil
}

// bridgeSlog makes slog.Default, and the loggers derived from it, also send
// their records to lp through the otelslog bridge, as a sink of the logger
// (logger.AddSink): the records get its level, sampling, context
// attributes and redaction. It returns the function that removes the sink,
// or logger.ErrNotChassisLogger when logger.Init did not build
// slog.Default.
func bridgeSlog(lp *sdklog.LoggerProvider, withSource bool) (remove func(), err error) {
	h := otelslog.NewHandler(scopeName, otelslog.WithLoggerProvider(lp), otelslog.WithSource(withSource))
	remove, err = logger.AddSink(slog.Default(), h)
	if err != nil {
		return nil, fmt.Errorf("observability: logs: %w", err)
	}
	return remove, nil
}
