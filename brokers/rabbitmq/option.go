package rabbitmq

import (
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/bachhieu/go-micro-chassis/brokers"
)

// Option configures a Client.
type Option func(*Client)

// WithConfig sets the config and skips the config section.
func WithConfig(c Config) Option {
	return func(cl *Client) { cl.cfg, cl.cfgSet = c, true }
}

// WithSubscription consumes queue and runs handler on its messages. Each
// subscription has its own Concurrency handlers. With Config.Declare the
// queue is bound to Config.Exchange with each of the routing keys, which may
// hold the * and # wildcards of a topic exchange.
func WithSubscription(queue string, handler brokers.Handler, routingKeys ...string) Option {
	return func(cl *Client) {
		cl.subs = append(cl.subs, &subscription{queue: queue, handler: handler, keys: routingKeys})
	}
}

// WithProcessorOptions sets the tracer provider, meter provider, ... of
// the message processing.
func WithProcessorOptions(opts ...brokers.ProcessorOption) Option {
	return func(cl *Client) { cl.procOpts = append(cl.procOpts, opts...) }
}

// WithPublisherTracing sets the tracer provider and propagator of Publish;
// the defaults are the global ones.
func WithPublisherTracing(tp trace.TracerProvider, prop propagation.TextMapPropagator) Option {
	return func(cl *Client) { cl.tp, cl.prop = tp, prop }
}
