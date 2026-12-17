package sqldb

import (
	"context"
	"time"

	"github.com/XSAM/otelsql"
	"go.opentelemetry.io/otel/attribute"
	semconv "go.opentelemetry.io/otel/semconv/v1.45.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/bachhieu/go-micro-chassis/logger"
)

// slowQueries is the tracer provider of a client with a slow threshold. Every
// statement already has a span, so its spans pass everything on to those of
// the real provider and, when they end, log the statement that was slow. It
// works without an OpenTelemetry SDK too.
type slowQueries struct {
	trace.TracerProvider
	module, client string
	threshold      time.Duration
}

func (q *slowQueries) Tracer(name string, opts ...trace.TracerOption) trace.Tracer {
	return &slowTracer{Tracer: q.TracerProvider.Tracer(name, opts...), q: q}
}

type slowTracer struct {
	trace.Tracer
	q *slowQueries
}

func (t *slowTracer) Start(ctx context.Context, name string, opts ...trace.SpanStartOption) (context.Context, trace.Span) {
	spanCtx, span := t.Tracer.Start(ctx, name, opts...) //nolint:spancheck // otelsql ends it
	if name == string(otelsql.MethodRows) {             // lasts as long as the service reads the rows
		return spanCtx, span //nolint:spancheck // otelsql ends it
	}
	return spanCtx, &slowSpan{Span: span, q: t.q, ctx: ctx, operation: name, begin: time.Now()}
}

type slowSpan struct {
	trace.Span
	q         *slowQueries
	ctx       context.Context //nolint:containedctx // the context of the statement, for its log record
	operation string
	query     string
	begin     time.Time
}

// IsRecording is always true: otelsql gives the query text only to a span
// that records.
func (s *slowSpan) IsRecording() bool { return true }

func (s *slowSpan) SetAttributes(attrs ...attribute.KeyValue) {
	for _, a := range attrs {
		if a.Key == semconv.DBQueryTextKey {
			s.query = a.Value.AsString()
		}
	}
	s.Span.SetAttributes(attrs...)
}

func (s *slowSpan) End(opts ...trace.SpanEndOption) {
	s.Span.End(opts...)
	duration := time.Since(s.begin)
	if duration < s.q.threshold {
		return
	}
	args := []any{"module", s.q.module, "client", s.q.client, "operation", s.operation, "duration", duration}
	if s.query != "" {
		args = append(args, "query", s.query)
	}
	logger.Warn(s.ctx, "slow query", args...)
}
