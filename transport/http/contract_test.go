package httpserver

import (
	"testing"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/transport"
)

func TestModuleContract(t *testing.T) {
	chassistest.RunModuleContract(t, func(testing.TB) app.Module {
		return transport.New(New(nil, WithConfig(DefaultConfig()), WithAddr("127.0.0.1:0")))
	})
}
