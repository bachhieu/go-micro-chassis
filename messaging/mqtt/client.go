// Package mqtt is the MQTT v5 adapter of the messaging contract, for
// brokers such as EMQX: a Client is one connection, as an app module, that
// publishes and runs the handlers of its subscriptions.
//
//	c := mqtt.New("telemetry",
//		mqtt.WithSubscription("devices/+/telemetry", handleTelemetry))
//	_ = a.Register(db, c, httpServer)
//	// in a handler:
//	err := c.Publish(ctx, &messaging.Message{Topic: "devices/42/commands", Payload: cmd})
//
// The section mqtt.<name> holds the broker URLs, credentials, session and
// processing settings; see Config.
//
// # Semantics
//
// Messages are received with QoS 1 and acknowledged (PUBACK) only once the
// handler returned nil, or once the message was published to the dead
// letter topic (see the messaging package for retries and dead letters).
// MQTT acknowledges in order, so a slow message holds back the
// acknowledgements of the later ones. The client asks the broker for at
// most Concurrency unacknowledged messages at a time (Receive Maximum).
//
// The broker sends an unacknowledged message again only on a new
// connection that resumes the session: set SessionExpiry and a stable
// ClientID for that, or SharedGroup, where EMQX sends the messages of a
// member that disconnected to another member. Headers are MQTT user
// properties; Message.ID is the "message-id" property Publish sets.
package mqtt

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/eclipse/paho.golang/autopaho"
	"github.com/eclipse/paho.golang/paho"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger"
	"github.com/bachhieu/go-micro-chassis/messaging"
)

const system = "mqtt"

// Errors returned by Publish and Check.
var (
	// ErrNotConnected means the client is not connected to the broker.
	ErrNotConnected = errors.New("mqtt: not connected")
)

type subscription struct {
	filter  string
	handler messaging.Handler
	proc    *messaging.Processor
	disp    *messaging.Dispatcher
}

// Client is an MQTT connection. It implements app.Module and
// messaging.Publisher.
type Client struct {
	name     string
	cfg      Config
	cfgSet   bool
	log      logger.Logger
	subs     []*subscription
	procOpts []messaging.ProcessorOption
	tp       trace.TracerProvider
	prop     propagation.TextMapPropagator

	cm         *autopaho.ConnectionManager
	cancelConn context.CancelFunc
	connected  atomic.Bool
	connectErr atomic.Pointer[error] // last connection error
	pending    sync.Map              // *messaging.Message -> *paho.Publish to acknowledge

	stopCtx    context.Context // cancelled when Stop begins
	stopCancel context.CancelFunc

	mu          sync.Mutex
	started     bool
	subscribed  bool // subscribe again on every new connection
	startCtx    context.Context
	startReturn chan struct{} // closed when Start returns
}

var (
	_ app.Module          = (*Client)(nil)
	_ messaging.Publisher = (*Client)(nil)
)

// Option configures a Client.
type Option func(*Client)

// WithConfig sets the config and skips the config section.
func WithConfig(c Config) Option {
	return func(cl *Client) { cl.cfg, cl.cfgSet = c, true }
}

// WithLogger sets the logger; the default is logger.Default().
func WithLogger(l logger.Logger) Option {
	return func(cl *Client) {
		if l != nil {
			cl.log = l
		}
	}
}

// WithSubscription subscribes to filter, which may hold the + and #
// wildcards, and runs handler on its messages. Each subscription has its
// own Concurrency handlers.
func WithSubscription(filter string, handler messaging.Handler) Option {
	return func(cl *Client) { cl.subs = append(cl.subs, &subscription{filter: filter, handler: handler}) }
}

// WithProcessorOptions sets the tracer provider, meter provider, ... of
// the message processing.
func WithProcessorOptions(opts ...messaging.ProcessorOption) Option {
	return func(cl *Client) { cl.procOpts = append(cl.procOpts, opts...) }
}

// WithPublisherTracing sets the tracer provider and propagator of Publish;
// the defaults are the global ones.
func WithPublisherTracing(tp trace.TracerProvider, prop propagation.TextMapPropagator) Option {
	return func(cl *Client) { cl.tp, cl.prop = tp, prop }
}

// New returns a client named name; its config section is mqtt.<name>.
func New(name string, opts ...Option) *Client {
	c := &Client{
		name: name, cfg: DefaultConfig(), log: logger.Default(), startReturn: make(chan struct{}),
	}
	c.stopCtx, c.stopCancel = context.WithCancel(context.Background())
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// Name returns the client name.
func (c *Client) Name() string { return c.name }

// Category returns "messaging".
func (*Client) Category() string { return "messaging" }

// Validate does nothing: Init reads and validates the config.
func (*Client) Validate(context.Context) error { return nil }

// Init reads the config section, unless WithConfig was given, and
// connects to the broker within ConnectTimeout. It does not subscribe yet:
// messages flow once Start runs.
func (c *Client) Init(ctx context.Context) error {
	cfg := c.cfg
	if !c.cfgSet {
		if err := config.UnmarshalKey(Section+"."+c.name, &cfg); err != nil && !errors.Is(err, config.ErrNotInitialized) {
			return fmt.Errorf("mqtt %s: %w", c.name, err)
		}
	}
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("mqtt %s: %w", c.name, err)
	}
	cfg = cfg.withClientID(c.name)
	c.cfg = cfg

	for _, s := range c.subs {
		if s.filter == "" || s.handler == nil {
			return fmt.Errorf("mqtt %s: subscription with an empty filter or a nil handler", c.name)
		}
		proc, err := messaging.NewProcessor(system, c.name, s.handler, cfg.ConsumerConfig,
			append([]messaging.ProcessorOption{messaging.WithLogger(c.log)}, c.procOpts...)...)
		if err != nil {
			return fmt.Errorf("mqtt %s: %w", c.name, err)
		}
		s.proc = proc
		s.disp = messaging.NewDispatcher(proc, c.settle)
	}

	pahoCfg, err := c.pahoConfig() //nolint:contextcheck // resubscribe uses the Start context
	if err != nil {
		return fmt.Errorf("mqtt %s: %w", c.name, err)
	}
	// The connection lives until Stop, not until the end of Init.
	connCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	cm, err := autopaho.NewConnection(connCtx, pahoCfg)
	if err != nil {
		cancel()
		return fmt.Errorf("mqtt %s: %w", c.name, err)
	}
	c.cm, c.cancelConn = cm, cancel

	waitCtx, waitCancel := context.WithTimeout(ctx, cfg.ConnectTimeout)
	defer waitCancel()
	if err := cm.AwaitConnection(waitCtx); err != nil {
		cancel()
		if last := c.connectErr.Load(); last != nil {
			err = *last
		}
		return fmt.Errorf("mqtt %s: connect: %w", c.name, err)
	}
	c.log.Info(ctx, "mqtt connected", "module", c.name, "client_id", cfg.ClientID)
	return nil
}

func (c *Client) pahoConfig() (autopaho.ClientConfig, error) {
	urls := make([]*url.URL, len(c.cfg.URLs))
	for i, s := range c.cfg.URLs {
		u, err := parseURL(s)
		if err != nil {
			return autopaho.ClientConfig{}, err
		}
		urls[i] = u
	}
	receiveMax := uint16(c.cfg.Concurrency) //nolint:gosec // validated <= 65535
	cfg := autopaho.ClientConfig{
		ServerUrls:                    urls,
		KeepAlive:                     uint16(c.cfg.KeepAlive / time.Second), //nolint:gosec // validated
		CleanStartOnInitialConnection: c.cfg.SessionExpiry == 0,
		SessionExpiryInterval:         uint32(c.cfg.SessionExpiry / time.Second), //nolint:gosec // validated
		ConnectTimeout:                c.cfg.ConnectTimeout,
		ConnectUsername:               c.cfg.Username,
		ConnectPassword:               []byte(c.cfg.Password.Reveal()),
		ConnectPacketBuilder: func(p *paho.Connect, _ *url.URL) (*paho.Connect, error) {
			if p.Properties == nil {
				p.Properties = &paho.ConnectProperties{}
			}
			p.Properties.ReceiveMaximum = &receiveMax
			return p, nil
		},
		OnConnectionUp: func(*autopaho.ConnectionManager, *paho.Connack) {
			c.connected.Store(true)
			c.connectErr.Store(nil)
			c.mu.Lock()
			resubscribe := c.subscribed
			c.mu.Unlock()
			if resubscribe {
				go c.resubscribe()
			}
		},
		OnConnectionDown: func() bool {
			c.connected.Store(false)
			c.log.Warn(context.Background(), "mqtt connection lost, reconnecting", "module", c.name)
			return true
		},
		OnConnectError: func(err error) {
			c.connectErr.Store(&err)
			c.log.Warn(context.Background(), "mqtt connect failed", "module", c.name, "err", err)
		},
		ClientConfig: paho.ClientConfig{
			ClientID:                   c.cfg.ClientID,
			EnableManualAcknowledgment: len(c.subs) > 0,
			OnPublishReceived:          []func(paho.PublishReceived) (bool, error){c.receive},
			OnClientError: func(err error) {
				c.log.Warn(context.Background(), "mqtt client error", "module", c.name, "err", err)
			},
		},
	}
	return cfg, nil
}

// Start subscribes, runs the handlers until Stop and returns once the
// messages in flight are settled.
func (c *Client) Start(ctx context.Context, ready func()) error {
	c.mu.Lock()
	if c.stopCtx.Err() != nil { // stopped before it started
		c.mu.Unlock()
		ready()
		return nil
	}
	c.started, c.startCtx = true, ctx
	c.mu.Unlock()
	defer close(c.startReturn)

	for _, s := range c.subs {
		s.disp.Start(ctx)
	}
	if len(c.subs) > 0 {
		if err := c.subscribe(ctx); err != nil {
			return err
		}
		c.mu.Lock()
		c.subscribed = true
		c.mu.Unlock()
	}
	ready()
	select {
	case <-c.stopCtx.Done():
	case <-ctx.Done():
	}
	return nil
}

func (c *Client) subscribe(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, c.cfg.ConnectTimeout)
	defer cancel()
	opts := make([]paho.SubscribeOptions, len(c.subs))
	for i, s := range c.subs {
		opts[i] = paho.SubscribeOptions{Topic: c.topicFilter(s.filter), QoS: c.cfg.QoS}
	}
	ack, err := c.cm.Subscribe(ctx, &paho.Subscribe{Subscriptions: opts})
	if err != nil {
		return fmt.Errorf("mqtt %s: subscribe: %w", c.name, err)
	}
	for i, reason := range ack.Reasons {
		if reason >= 0x80 {
			return fmt.Errorf("mqtt %s: subscribe %s refused with reason code 0x%02x", c.name, opts[i].Topic, reason)
		}
	}
	c.log.Info(ctx, "mqtt subscribed", "module", c.name, "filters", len(opts))
	return nil
}

// resubscribe subscribes again after a reconnection: a session that did
// not survive lost its subscriptions.
func (c *Client) resubscribe() {
	c.mu.Lock()
	ctx := c.startCtx
	c.mu.Unlock()
	if err := c.subscribe(context.WithoutCancel(ctx)); err != nil {
		c.connectErr.Store(&err)
		c.log.Error(ctx, "mqtt resubscribe failed", "module", c.name, "err", err)
	}
}

func (c *Client) topicFilter(filter string) string {
	if c.cfg.SharedGroup == "" {
		return filter
	}
	return "$share/" + c.cfg.SharedGroup + "/" + filter
}

// receive runs on paho's single routing goroutine: it hands the message to
// a handler of its subscription, waiting for a free one.
func (c *Client) receive(pr paho.PublishReceived) (bool, error) {
	s := c.match(pr.Packet.Topic)
	if s == nil {
		return false, nil
	}
	msg := fromPacket(pr.Packet)
	c.pending.Store(msg, &ackRef{client: pr.Client, packet: pr.Packet})
	if err := s.disp.Submit(c.stopCtx, msg); err != nil {
		c.pending.Delete(msg) // stopping: not acknowledged, sent again later
		return false, nil     //nolint:nilerr // not an error of the message
	}
	return true, nil
}

func (c *Client) match(topic string) *subscription {
	for _, s := range c.subs {
		if matchTopic(s.filter, topic) {
			return s
		}
	}
	return nil
}

type ackRef struct {
	client *paho.Client
	packet *paho.Publish
}

// settle acknowledges msg, after publishing it to the dead letter topic
// if needed, or leaves it unacknowledged (Abandon).
func (c *Client) settle(ctx context.Context, msg *messaging.Message, outcome messaging.Outcome, cause error) {
	v, ok := c.pending.LoadAndDelete(msg)
	if !ok {
		return
	}
	ref, _ := v.(*ackRef) //nolint:errcheck // always an *ackRef
	switch outcome {
	case messaging.Abandon:
		return
	case messaging.DeadLetter:
		dl := c.subFor(msg).proc.DeadLetterMessage(msg, cause)
		if err := c.publish(ctx, dl, max(c.cfg.QoS, 1)); err != nil {
			c.log.Error(ctx, "dead letter publish failed: message not acknowledged",
				"module", c.name, "topic", msg.Topic, "message_id", msg.ID, "err", err)
			return
		}
	}
	if err := ref.client.Ack(ref.packet); err != nil {
		c.log.Error(ctx, "mqtt ack failed", "module", c.name, "topic", msg.Topic, "message_id", msg.ID, "err", err)
	}
}

func (c *Client) subFor(msg *messaging.Message) *subscription {
	if s := c.match(msg.Topic); s != nil {
		return s
	}
	return c.subs[0]
}

// Publish publishes msg to msg.Topic with the configured QoS; with QoS 1
// it returns once the broker acknowledged it. It sets msg.ID, and the
// "message-id" header, if msg.ID was empty.
func (c *Client) Publish(ctx context.Context, msg *messaging.Message) error {
	return c.publish(ctx, msg, c.cfg.QoS)
}

func (c *Client) publish(ctx context.Context, msg *messaging.Message, qos byte) error {
	if msg.Topic == "" {
		return errors.New("mqtt: publish: empty topic")
	}
	if c.cm == nil || !c.connected.Load() {
		return fmt.Errorf("mqtt %s: publish to %s: %w", c.name, msg.Topic, ErrNotConnected)
	}
	if msg.ID == "" {
		msg.ID = messaging.NewID()
	}
	ctx, end := messaging.StartPublish(ctx, system, msg, c.tp, c.prop)
	msg.SetHeader(messaging.HeaderMessageID, msg.ID)
	resp, err := c.cm.Publish(ctx, toPacket(msg, qos))
	if err == nil && resp != nil && resp.ReasonCode >= 0x80 {
		err = fmt.Errorf("refused with reason code 0x%02x", resp.ReasonCode)
	}
	if err != nil {
		err = fmt.Errorf("mqtt %s: publish to %s: %w", c.name, msg.Topic, err)
	}
	end(err)
	return err
}

// Stop stops taking messages, waits for those in flight within the
// deadline of ctx, then disconnects.
func (c *Client) Stop(ctx context.Context) error {
	c.mu.Lock()
	c.stopCancel()
	started := c.started
	c.mu.Unlock()

	var errs []error
	if started {
		<-c.startReturn
	}
	for _, s := range c.subs {
		if s.disp != nil {
			if err := s.disp.Stop(ctx); err != nil {
				errs = append(errs, err)
			}
		}
	}
	if c.cm != nil {
		if err := c.cm.Disconnect(ctx); err != nil && c.connected.Load() {
			errs = append(errs, fmt.Errorf("disconnect: %w", err))
		}
		c.cancelConn()
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("mqtt %s: %w", c.name, err)
	}
	return nil
}

// Check reports whether the client is connected.
func (c *Client) Check(context.Context) error {
	if c.connected.Load() {
		return nil
	}
	if err := c.connectErr.Load(); err != nil {
		return fmt.Errorf("%w: %w", ErrNotConnected, *err)
	}
	return ErrNotConnected
}
