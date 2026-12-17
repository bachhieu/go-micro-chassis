//go:build integration

package nats_test

import (
	"testing"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/brokers/nats"
	"github.com/bachhieu/go-micro-chassis/chassistest"
)

func TestIntegrationModuleContract(t *testing.T) {
	cfg := baseConfig(t) // skips without a server, which a subtest cannot do for t
	var in inbox
	t.Run("jetstream", func(t *testing.T) {
		chassistest.RunModuleContract(t, func(testing.TB) app.Module {
			return newClient(cfg, nats.WithSubscription(cfg.Stream+".a", in.handle))
		})
	})
	t.Run("core", func(t *testing.T) {
		core := coreConfig(t)
		chassistest.RunModuleContract(t, func(testing.TB) app.Module {
			return newClient(core, nats.WithSubscription(newName(), in.handle))
		})
	})
}
