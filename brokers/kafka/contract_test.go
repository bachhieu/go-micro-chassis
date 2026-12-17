//go:build integration

package kafka_test

import (
	"testing"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/brokers/kafka"
	"github.com/bachhieu/go-micro-chassis/chassistest"
)

func TestIntegrationModuleContract(t *testing.T) {
	cfg := baseConfig(t) // skips without a broker, which a subtest cannot do for t
	topic := newTopic(t)
	var in inbox
	chassistest.RunModuleContract(t, func(testing.TB) app.Module {
		return newClient(cfg, kafka.WithSubscription(topic, in.handle))
	})
}
