package fiberserver

import (
	"testing"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/transport"
)

func TestModuleContract(t *testing.T) {
	useConfig(t, map[string]any{"addr": "127.0.0.1:0"})
	chassistest.RunModuleContract(t, func(testing.TB) app.Module { return transport.New(New(nil)) })
}
