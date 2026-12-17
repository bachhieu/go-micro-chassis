//go:build integration

package mqtt_test

import (
	"testing"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/messaging/mqtt"
)

func TestIntegrationModuleContract(t *testing.T) {
	var in inbox
	chassistest.RunModuleContract(t, func(testing.TB) app.Module {
		return newClient(baseConfig(t), mqtt.WithSubscription(prefix()+"/+/events", in.handle))
	})
}
