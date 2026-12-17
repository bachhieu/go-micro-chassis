package nats

import (
	"strings"

	"github.com/nats-io/nats.go"

	"github.com/bachhieu/go-micro-chassis/brokers"
)

// reservedPrefix starts the headers that tell the server what to do.
const reservedPrefix = "Nats-"

func toMsg(msg *brokers.Message) *nats.Msg {
	m := nats.NewMsg(msg.Topic)
	m.Data = msg.Payload
	for k, v := range msg.Headers {
		m.Header.Set(k, v)
	}
	return m
}

// fromMsg turns what was received into a message. The reserved headers are
// left out: they must not take effect again when the message is published to
// the dead letter subject.
func fromMsg(subject string, data []byte, header nats.Header) *brokers.Message {
	msg := &brokers.Message{Topic: subject, Payload: data}
	for k, v := range header {
		if len(v) > 0 && !strings.HasPrefix(k, reservedPrefix) {
			msg.SetHeader(k, v[len(v)-1])
		}
	}
	msg.ID = msg.Header(brokers.HeaderMessageID)
	if msg.ID == "" { // published by another library
		msg.ID = header.Get(nats.MsgIdHdr)
	}
	return msg
}

// covers reports whether every subject that matches b also matches filter.
// Both may hold the wildcards * (one token) and > (the remaining tokens).
func covers(filter, b string) bool {
	f, s := strings.Split(filter, "."), strings.Split(b, ".")
	for i, token := range f {
		switch {
		case i >= len(s):
			return false
		case token == ">":
			return true
		case s[i] == ">":
			return false
		case token != "*" && token != s[i]:
			return false
		}
	}
	return len(f) == len(s)
}

// streamSubjects returns subjects without those another one covers: the
// subjects of a stream must not overlap.
func streamSubjects(subjects []string) []string {
	var out []string
	for i, s := range subjects {
		covered := false
		for j, other := range subjects {
			// Of two equal subjects the first one stays.
			if i != j && covers(other, s) && (other != s || j < i) {
				covered = true
			}
		}
		if !covered {
			out = append(out, s)
		}
	}
	return out
}

// consumerName returns the name of the durable consumer of a subscription.
func consumerName(group, subject string) string {
	return group + "-" + strings.NewReplacer(".", "_", "*", "any", ">", "all").Replace(subject)
}
