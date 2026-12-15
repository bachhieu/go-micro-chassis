package mqtt

import (
	"strings"

	"github.com/eclipse/paho.golang/paho"

	"github.com/bachhieu/go-micro-chassis/messaging"
)

func toPacket(msg *messaging.Message, qos byte) *paho.Publish {
	props := &paho.PublishProperties{}
	for k, v := range msg.Headers {
		props.User.Add(k, v)
	}
	return &paho.Publish{Topic: msg.Topic, QoS: qos, Payload: msg.Payload, Properties: props}
}

func fromPacket(p *paho.Publish) *messaging.Message {
	msg := &messaging.Message{Topic: p.Topic, Payload: p.Payload}
	if p.Properties != nil {
		for _, u := range p.Properties.User {
			msg.SetHeader(u.Key, u.Value)
		}
	}
	msg.ID = msg.Header(messaging.HeaderMessageID)
	return msg
}

// matchTopic reports whether topic matches filter, with the MQTT + (one
// level) and # (the remaining levels) wildcards.
func matchTopic(filter, topic string) bool {
	f := strings.Split(filter, "/")
	t := strings.Split(topic, "/")
	for i, level := range f {
		switch {
		case level == "#":
			return true
		case i >= len(t):
			return false
		case level == "+":
			if strings.HasPrefix(t[i], "$") && i == 0 {
				return false
			}
		case level != t[i]:
			return false
		}
	}
	return len(f) == len(t)
}
