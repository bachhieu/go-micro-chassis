package rabbitmq

import (
	"fmt"
	"strings"

	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/bachhieu/go-micro-chassis/brokers"
)

// deliveryCountHeader is set by quorum queues: how many times the message
// was delivered before.
const deliveryCountHeader = "x-delivery-count"

func toPublishing(msg *brokers.Message) amqp.Publishing {
	p := amqp.Publishing{MessageId: msg.ID, Body: msg.Payload, DeliveryMode: amqp.Persistent}
	if len(msg.Headers) > 0 {
		p.Headers = make(amqp.Table, len(msg.Headers))
		for k, v := range msg.Headers {
			p.Headers[k] = v
		}
	}
	return p
}

func fromDelivery(d *amqp.Delivery) *brokers.Message {
	msg := &brokers.Message{ID: d.MessageId, Topic: d.RoutingKey, Payload: d.Body, Delivery: deliveries(d)}
	for k, v := range d.Headers {
		if brokerHeader(k) {
			continue
		}
		switch v := v.(type) {
		case nil, amqp.Table, []any: // only other libraries send these
		case []byte:
			msg.SetHeader(k, string(v))
		default:
			msg.SetHeader(k, fmt.Sprint(v))
		}
	}
	return msg
}

// brokerHeader reports whether the broker wrote the header: it tells about
// this delivery, so it must not be published again.
func brokerHeader(key string) bool {
	if key == deliveryCountHeader || key == "x-acquired-count" {
		return true
	}
	for _, prefix := range []string{"x-death", "x-first-death-", "x-last-death-"} {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}

// deliveries returns the number of deliveries of d, this one included, or 0
// when the queue did not count them.
func deliveries(d *amqp.Delivery) int {
	switch n := d.Headers[deliveryCountHeader].(type) {
	case int64:
		return int(n) + 1
	case int32:
		return int(n) + 1
	}
	if d.Redelivered {
		return 0
	}
	return 1
}
