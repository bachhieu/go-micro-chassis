//go:build integration

package redisstream_test

import (
	"context"
	"testing"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/logger"
	"github.com/bachhieu/go-micro-chassis/messaging"
	"github.com/bachhieu/go-micro-chassis/messaging/redisstream"
)

func TestIntegrationModuleContract(t *testing.T) {
	f := newFixture(t)
	chassistest.RunModuleContract(t, func(testing.TB) app.Module {
		return redisstream.NewConsumer("events", func(context.Context, *messaging.Message) error { return nil },
			redisstream.WithConfig(f.config()), redisstream.WithClient(f.client), redisstream.WithLogger(logger.Nop()))
	})
}
