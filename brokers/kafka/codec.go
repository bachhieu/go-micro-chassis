package kafka

import (
	"fmt"

	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/bachhieu/go-micro-chassis/brokers"
)

func toRecord(msg *brokers.Message) *kgo.Record {
	r := &kgo.Record{Topic: msg.Topic, Value: msg.Payload}
	if msg.Key != "" { // without a key the client picks the partition
		r.Key = []byte(msg.Key)
	}
	for k, v := range msg.Headers {
		r.Headers = append(r.Headers, kgo.RecordHeader{Key: k, Value: []byte(v)})
	}
	return r
}

// fromRecord turns a record into a message. A record that was not published
// by this package gets its position in the topic as ID.
func fromRecord(r *kgo.Record) *brokers.Message {
	msg := &brokers.Message{Topic: r.Topic, Key: string(r.Key), Payload: r.Value}
	for _, h := range r.Headers {
		msg.SetHeader(h.Key, string(h.Value))
	}
	msg.ID = msg.Header(brokers.HeaderMessageID)
	if msg.ID == "" {
		msg.ID = fmt.Sprintf("%s-%d-%d", r.Topic, r.Partition, r.Offset)
	}
	return msg
}
