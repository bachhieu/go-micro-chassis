//go:build integration

package redisstream_test

import (
	"context"
	"testing"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/brokers"
	"github.com/bachhieu/go-micro-chassis/brokers/redisstream"
	"github.com/bachhieu/go-micro-chassis/chassistest"
)

func TestIntegrationModuleContract(t *testing.T) {
	f := newFixture(t)
	chassistest.RunModuleContract(t, func(testing.TB) app.Module {
		return redisstream.NewConsumer("events", func(context.Context, *brokers.Message) error { return nil },
			redisstream.WithConfig(f.config()), redisstream.WithClient(f.client))
	})
}
