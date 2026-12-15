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

// logSettings returns what the OpenTelemetry path needs from the logger
// section (logger.DefaultSection): the extra redact keys and add_source.
// A logger initialized from another section is not seen: its extra redact
// keys are then not applied to the exported records.
func logSettings() (logger.Config, error) {
	cfg := logger.DefaultConfig()
	if err := config.UnmarshalKey(logger.DefaultSection, &cfg); err != nil && !errors.Is(err, config.ErrNotInitialized) {
		return cfg, fmt.Errorf("observability: logs: %w", err)
	}
	return cfg, nil
}

// builtinHandler is the handler slog.Default has before anyone sets it.
var builtinHandler = slog.Default().Handler()

// isBuiltin reports whether h is the handler of slog's builtin default
// logger, or derived from it with WithAttrs/WithGroup. That handler writes
// through the standard log package, which slog.SetDefault redirects to the
// new default: wrapping it would loop.
func isBuiltin(h slog.Handler) bool {
	return h == builtinHandler || fmt.Sprintf("%T", h) == "*slog.defaultHandler"
}

// bridgeSlog makes slog.Default also send its records to lp, after the
// logger's redaction, and returns the function that puts the previous
// default back. It does nothing, and returns false, when slog.Default is
// still slog's builtin logger (logger.Init was not called).
func bridgeSlog(lp *sdklog.LoggerProvider, logCfg logger.Config) (restore func(), ok bool) {
	prev := slog.Default()
	if isBuiltin(prev.Handler()) {
		return func() {}, false
	}
	// otelslog gets the records unredacted: the logger redacts in the
	// ReplaceAttr of its own handlers, which the bridge does not go through.
	otelHandler := logger.RedactHandler(
		otelslog.NewHandler(scopeName, otelslog.WithLoggerProvider(lp), otelslog.WithSource(logCfg.AddSource)),
		logCfg.RedactKeys,
	)
	bridged := slog.New(teeHandler{primary: prev.Handler(), secondary: otelHandler})
	slog.SetDefault(bridged)
	return func() {
		// Leave a default set after ours alone.
		if slog.Default() == bridged {
			slog.SetDefault(prev)
		}
	}, true
}

// teeHandler sends each record to primary, the logger, and to secondary,
// the OpenTelemetry bridge. The logger decides the level: secondary only
// gets records primary is enabled for.
type teeHandler struct {
	primary, secondary slog.Handler
}

func (h teeHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.primary.Enabled(ctx, level)
}

func (h teeHandler) Handle(ctx context.Context, r slog.Record) error {
	err := h.primary.Handle(ctx, r.Clone())
	if h.secondary.Enabled(ctx, r.Level) {
		err = errors.Join(err, h.secondary.Handle(ctx, r))
	}
	return err
}

func (h teeHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return teeHandler{primary: h.primary.WithAttrs(attrs), secondary: h.secondary.WithAttrs(attrs)}
}

func (h teeHandler) WithGroup(name string) slog.Handler {
	return teeHandler{primary: h.primary.WithGroup(name), secondary: h.secondary.WithGroup(name)}
}
