package redisstream

import (
	"strings"

	"github.com/redis/go-redis/v9"

	"github.com/bachhieu/go-micro-chassis/messaging"
)

// An entry holds the payload in the field "payload" and each header in a
// field "h:<name>".
const (
	fieldPayload = "payload"
	headerPrefix = "h:"
)

func encode(msg *messaging.Message) map[string]any {
	values := make(map[string]any, len(msg.Headers)+2)
	values[fieldPayload] = msg.Payload
	for k, v := range msg.Headers {
		values[headerPrefix+k] = v
	}
	if msg.ID != "" {
		values[headerPrefix+messaging.HeaderMessageID] = msg.ID
	}
	return values
}

// decode turns a stream entry into a message whose ID is the entry ID. A
// message published with an ID, such as a dead letter, keeps that one in
// its "message-id" header.
func decode(stream string, x redis.XMessage, delivery int) *messaging.Message {
	msg := &messaging.Message{ID: x.ID, Topic: stream, Delivery: delivery}
	for k, v := range x.Values {
		s, _ := v.(string) //nolint:errcheck // go-redis returns strings
		if k == fieldPayload {
			msg.Payload = []byte(s)
			continue
		}
		if name, ok := strings.CutPrefix(k, headerPrefix); ok {
			msg.SetHeader(name, s)
		}
	}
	return msg
}
