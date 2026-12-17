// Package brokers is the broker-neutral contract of the broker adapters
// (brokers/kafka, brokers/nats, brokers/rabbitmq, brokers/mqtt and
// brokers/redisstream): the Message a handler gets, the Publisher
// interface, and the processing every consumer shares, so that all of them
// retry, dead-letter, trace and count the same way.
//
// # Delivery semantics
//
// Consumers deliver at least once: a message is acknowledged only after
// its handler returned nil, or after it was written to the dead letter
// destination. A crash or a redelivery can run a handler twice for one
// message, so handlers must be idempotent, e.g. keyed on Message.ID. No
// adapter promises exactly-once processing.
//
// A handler error is retried in process with the consumer's retry policy
// (resilience/retry). Return retry.Permanent(err) for an error that will
// not go away, such as a payload that does not parse: the message goes to
// the dead letter destination at once. A panic counts as permanent too,
// and so does a contract.Error 4xx other than 429, such as contract.NotFound.
//
// # Shutdown
//
// Stop stops fetching, then waits for the running handlers within the
// shutdown deadline. A handler still running at the deadline sees its
// context cancelled; its message is not acknowledged and the broker
// delivers it again later, to this service or another replica.
//
// # Tracing
//
// Publish starts a producer span and writes its context into the message
// headers with the global propagator; consumers start a consumer span
// whose parent is read from those headers, so a trace goes from the HTTP
// request that published to the handler that consumed.
package brokers

import (
	"context"
)

// Message is a message as published and as delivered to a handler.
type Message struct {
	// ID identifies the message for deduplication: the stream entry ID on
	// Redis Streams, the message ID property on RabbitMQ, the "message-id"
	// header on the others. Publish sets it.
	ID string
	// Topic is the stream, topic, subject or routing key the message was
	// published to.
	Topic string
	// Key is the partition key on Kafka: messages with the same key stay in
	// order. The other brokers have no such key and ignore it.
	Key string
	// Payload is the body, opaque to the chassis.
	Payload []byte
	// Headers carry metadata such as the trace context.
	Headers map[string]string
	// Delivery counts the deliveries of the message, 1 for the first; 0
	// when the broker does not tell.
	Delivery int
}

// Header returns the header key, or "" when the message has none.
func (m *Message) Header(key string) string {
	return m.Headers[key]
}

// SetHeader sets the header key, creating the map if needed.
func (m *Message) SetHeader(key, value string) {
	if m.Headers == nil {
		m.Headers = make(map[string]string)
	}
	m.Headers[key] = value
}

// Handler processes one message. It returns nil once the message is
// handled: the consumer then acknowledges it.
type Handler func(ctx context.Context, msg *Message) error

// Publisher publishes messages to a broker.
type Publisher interface {
	// Publish sends msg to msg.Topic and returns once the broker accepted
	// it. It sets msg.ID if it was empty and adds the trace headers.
	Publish(ctx context.Context, msg *Message) error
}

// Headers the consumers set on a dead-lettered message, on top of the
// headers it had.
const (
	// HeaderMessageID carries Message.ID on brokers without message IDs.
	HeaderMessageID = "message-id"
	// HeaderDeadLetterTopic is the topic the message was consumed from.
	HeaderDeadLetterTopic = "x-dead-letter-topic"
	// HeaderDeadLetterReason is the last handler error, truncated.
	HeaderDeadLetterReason = "x-dead-letter-reason"
	// HeaderDeadLetterDelivery is the delivery count when it was
	// dead-lettered.
	HeaderDeadLetterDelivery = "x-dead-letter-delivery"
)
